// Package compress implements an intelligent context manager (Phase 2 / s06).
//
// Unlike the original v1 (which only wrote a side-car summary file), this
// plugin actively rewrites the live LLMRequest.Contents via a
// BeforeModelCallback so the conversation passed to the model stays under
// budget. Compression is a pipeline of passes — dedupe, truncate, drop
// unused skills, summarise the middle — applied in order until the token
// count drops below a soft target.
//
// Triggers:
//   - SOFT (default 75% of WindowTokens): runs the cheap passes only.
//   - HARD (default 92%): runs the full pipeline, including LLM summary.
//   - compact_now tool: lets the agent request compression explicitly.
//   - Task switch: a heuristic on user turns flips a per-session
//     forceCompact flag (see tasksniff.go).
//
// The .agent_memory.md side-car is kept as an audit trail, not as the
// agent's only memory of dropped turns.
package compress

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/events"
)

// Defaults.
const (
	DefaultWindowTokens       = 200_000 // safe baseline (Claude 3.5 Sonnet)
	DefaultSoftRatio          = 0.75
	DefaultHardRatio          = 0.92
	DefaultKeepHeadTurns      = 2
	DefaultKeepRecentTurns    = 4
	DefaultToolResultMaxBytes = 4096
	DefaultMemoryPath         = ".agent_memory.md"
	DefaultStateLogEvery      = 5
	DefaultStateLogPath       = ".agent_statelog.json"
	// DefaultReserveTokens is the headroom kept free for the model's reply
	// (and the estimate's error): the hard trigger never fires later than
	// WindowTokens - ReserveTokens.
	DefaultReserveTokens = 16_000
)

// Config controls compression behaviour. v2 is a breaking change from v1:
// the single Threshold field is replaced by a window+ratio model so the
// same configuration scales across providers.
type Config struct {
	// WindowTokens is the model's effective context window in tokens.
	// Soft and hard triggers fire at SoftRatio*WindowTokens and
	// HardRatio*WindowTokens respectively. Defaults to DefaultWindowTokens.
	WindowTokens int
	// SoftRatio (0..1) — proactive trigger. Runs cheap passes only.
	SoftRatio float64
	// HardRatio (0..1) — safety-net trigger. Runs the full pipeline,
	// including LLM-backed middle summarisation.
	HardRatio float64
	// KeepHeadTurns is the count of leading turns preserved verbatim
	// (typically the original user goal + first lead reply).
	KeepHeadTurns int
	// KeepRecentTurns is the count of trailing turns preserved verbatim
	// to maintain immediate coherence. It is a floor when KeepRecentTokens
	// is set.
	KeepRecentTurns int
	// KeepRecentTokens, when > 0, sizes the verbatim tail by tokens instead
	// of by turn count: the tail grows backwards until it holds about this
	// many tokens (never fewer than KeepRecentTurns turns, never more than a
	// quarter of the soft limit). Four turns is two tool round trips — after
	// a compaction the agent lost the file it was editing.
	KeepRecentTokens int
	// ReserveTokens is the headroom kept for the reply: the hard trigger
	// fires at min(HardRatio*WindowTokens, WindowTokens-ReserveTokens).
	// Ignored when the window is too small to afford it.
	ReserveTokens int
	// ToolResultMaxBytes caps individual FunctionResponse payloads.
	ToolResultMaxBytes int
	// LLM is used to summarise the dropped middle. If nil, an extractive
	// fallback is used (no model call).
	LLM model.LLM
	// AuditPathFunc returns the per-session audit log path. When nil,
	// the AuditPath field is used; when both are empty, audit logging
	// is disabled.
	AuditPathFunc func(userID, sessionID string) string
	// AuditPath is the single audit log path used when AuditPathFunc is
	// nil. Suitable for single-user demos only.
	AuditPath string
	// EventBus, when non-nil, receives compression_start / compression_end
	// / compression_skipped events. Allows the TUI and file logger to
	// observe compression activity in real time.
	EventBus *events.Bus
	// StateLogLLM is the model used to extract durable facts into a
	// per-session State Log. If nil, the main LLM is used; if both are
	// nil, State Log extraction is disabled.
	StateLogLLM model.LLM
	// StateLogEvery is the cadence (in AfterModel callbacks) at which
	// the State Log is refreshed. Defaults to DefaultStateLogEvery.
	StateLogEvery int
	// StateLogPathFunc returns the per-session State Log file path. When
	// nil, StateLogPath is used.
	StateLogPathFunc func(userID, sessionID string) string
	// StateLogPath is the single State Log path used when
	// StateLogPathFunc is nil. Suitable for single-user demos only.
	StateLogPath string
	// MaxSessions bounds how many per-session states are kept (0 = no bound).
	// A sub-agent gets a fresh session for every call, so without a bound its
	// manager would keep one state per call for the generation's lifetime.
	MaxSessions int
}

func (c *Config) applyDefaults() {
	if c.WindowTokens <= 0 {
		c.WindowTokens = DefaultWindowTokens
	}
	if c.SoftRatio <= 0 {
		c.SoftRatio = DefaultSoftRatio
	}
	if c.HardRatio <= 0 {
		c.HardRatio = DefaultHardRatio
	}
	if c.KeepHeadTurns <= 0 {
		c.KeepHeadTurns = DefaultKeepHeadTurns
	}
	if c.KeepRecentTurns <= 0 {
		c.KeepRecentTurns = DefaultKeepRecentTurns
	}
	if c.ReserveTokens <= 0 {
		c.ReserveTokens = DefaultReserveTokens
	}
	if c.ToolResultMaxBytes <= 0 {
		c.ToolResultMaxBytes = DefaultToolResultMaxBytes
	}
	if c.AuditPathFunc == nil {
		path := c.AuditPath
		if path == "" {
			path = DefaultMemoryPath
		}
		c.AuditPathFunc = func(_, _ string) string { return path }
	}
	if c.StateLogEvery <= 0 {
		c.StateLogEvery = DefaultStateLogEvery
	}
	if c.StateLogPathFunc == nil {
		path := c.StateLogPath
		if path == "" {
			path = DefaultStateLogPath
		}
		c.StateLogPathFunc = func(_, _ string) string { return path }
	}
}

// sessionState is the per-(userID, sessionID) bookkeeping.
type sessionState struct {
	mu               sync.Mutex
	lastTokenCount   atomic.Int64
	forceCompact     atomic.Bool
	totalTurns       atomic.Int64 // monotonically incremented in afterModel; stamped into StateLog
	recentUserTurns  []string     // last few user prompts; used by task-switch sniffer
	recentModelTurns []string     // last few model responses (text + tool calls); used by state-log extractor
	sumCache         *summaryCache
	stateLog         stateLogState
	// stateLogRefreshing guards against overlapping async State Log
	// refreshes for this session: while one extractor goroutine is running,
	// further due-refreshes are skipped (turnsSince keeps climbing, so the
	// next turn after it finishes still triggers one).
	stateLogRefreshing atomic.Bool
	// ckpt is the last compaction, reused on later calls (checkpoint.go);
	// sub is how the request being handled was built from it. Both under mu.
	ckpt *checkpoint
	sub  substitution
	// lastCompactAfter is the request size right after the last compaction:
	// a soft compaction waits until the request has grown by
	// softRecompactGrowth of the window since then (hard ones never wait).
	lastCompactAfter  atomic.Int64
	userID, sessionID string
}

// Plugin returns the configured plugin plus a Wait function (kept for API
// compatibility; the v2 plugin runs synchronously inside callbacks so
// Wait is now a no-op).
func Plugin(name string, cfg Config) (*plugin.Plugin, func(), error) {
	p, _, wait, err := PluginWithTools(name, cfg)
	return p, wait, err
}

// PluginWithTools is the full constructor: it returns the plugin, the
// /compact tool list (mount via Toolset on the agent), a Wait function
// (no-op, kept for compatibility), and any construction error.
func PluginWithTools(name string, cfg Config) (*plugin.Plugin, []tool.Tool, func(), error) {
	cfg.applyDefaults()
	mgr := newManager(cfg)
	// When an EventBus is configured, honour EventCompressNow requests so
	// the web UI's "Compress Now" button can queue a forced compression cycle
	// for a specific session without requiring a code-level callback.
	if cfg.EventBus != nil {
		cfg.EventBus.On(events.EventCompressNow, func(_ string, p map[string]any) {
			userID, _ := p["user_id"].(string)
			sessionID, _ := p["session_id"].(string)
			if userID != "" && sessionID != "" {
				mgr.state(userID, sessionID).forceCompact.Store(true)
			}
		})
	}
	p, err := plugin.New(plugin.Config{
		Name:                 name,
		BeforeModelCallback:  llmagent.BeforeModelCallback(mgr.beforeModel),
		AfterModelCallback:   llmagent.AfterModelCallback(mgr.afterModel),
		OnModelErrorCallback: llmagent.OnModelErrorCallback(mgr.onModelError),
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return p, mgr.tools(), mgr.waitStateLog, nil
}

// waitStateLog blocks until all in-flight async State Log refreshes have
// finished. Exposed as the plugin's Wait func and used by tests; production
// callers generally never need it (refreshes are best-effort and detached).
func (m *manager) waitStateLog() { m.refreshWG.Wait() }

// stateLogRefreshTimeout bounds a single detached State Log extraction so a
// hung provider call can't leak a goroutine indefinitely.
const stateLogRefreshTimeout = 60 * time.Second

// manager owns all session state and the compression pipeline.
type manager struct {
	cfg      Config
	sessions sync.Map // string -> *sessionState
	// order is the insertion order of session keys, kept only when
	// cfg.MaxSessions bounds the map (oldest evicted first).
	orderMu sync.Mutex
	order   []string
	// refreshWG tracks in-flight async State Log refreshes so callers (and
	// tests) can wait for them to settle. The State Log extractor makes a
	// blocking LLM call; it now runs on a detached goroutine (never on the
	// live turn's goroutine), so this is the only way to observe completion.
	refreshWG sync.WaitGroup
}

func newManager(cfg Config) *manager { return &manager{cfg: cfg} }

func (m *manager) state(userID, sessionID string) *sessionState {
	key := userID + "\x00" + sessionID
	if v, ok := m.sessions.Load(key); ok {
		return v.(*sessionState)
	}
	v, loaded := m.sessions.LoadOrStore(key, &sessionState{sumCache: newSummaryCache(), userID: userID, sessionID: sessionID})
	if !loaded && m.cfg.MaxSessions > 0 {
		m.orderMu.Lock()
		m.order = append(m.order, key)
		for len(m.order) > m.cfg.MaxSessions {
			m.sessions.Delete(m.order[0])
			m.order = m.order[1:]
		}
		m.orderMu.Unlock()
	}
	return v.(*sessionState)
}

// AgentCallbacks returns compression as agent-level callbacks, for an agent
// that no runner plugin reaches — a sub-agent runs in agenttool's private,
// plugin-less runner, so the squad's compress plugin never sees its requests.
// The pair is the plugin's BeforeModel (triggers against cfg.WindowTokens,
// request overhead counted, call/result pairs kept together) and OnModelError
// (overflow → compact → one non-streamed retry with cfg.LLM, which must be THIS
// agent's model). No State Log extraction (it would cost a model call every few
// steps of every sub-agent) and no audit file unless AuditPathFunc is given.
func AgentCallbacks(cfg Config) (llmagent.BeforeModelCallback, llmagent.OnModelErrorCallback) {
	if cfg.AuditPathFunc == nil && cfg.AuditPath == "" {
		cfg.AuditPathFunc = func(_, _ string) string { return "" }
	}
	if cfg.StateLogPathFunc == nil && cfg.StateLogPath == "" {
		cfg.StateLogPathFunc = func(_, _ string) string { return "" }
	}
	cfg.applyDefaults()
	m := newManager(cfg)
	return llmagent.BeforeModelCallback(m.beforeModel), llmagent.OnModelErrorCallback(m.onModelError)
}

// limits computes the soft and hard triggers. The hard trigger is HardRatio
// of the window, but never closer to the window than reserve (a 32k-window
// model at 92 % would leave 2.5k tokens for the reply); a window too small to
// afford the reserve keeps the plain ratio. The soft trigger keeps the
// configured soft/hard proportion under it.
func limits(window, reserve int, softRatio, hardRatio float64) (soft, hard int) {
	hard = int(float64(window) * hardRatio)
	if r := window - reserve; r >= window/2 && r < hard {
		hard = r
	}
	soft = int(float64(window) * softRatio)
	if hardRatio > 0 {
		if s := int(float64(hard) * softRatio / hardRatio); s < soft {
			soft = s
		}
	}
	return soft, hard
}

// Limits returns the soft and hard triggers the plugin uses for a model with
// this window and reply reserve (0 ⇒ the defaults), so a surface can draw the
// same thresholds the plugin acts on.
func Limits(window, reserve int) (windowTokens, soft, hard int) {
	if window <= 0 {
		window = DefaultWindowTokens
	}
	if reserve <= 0 {
		reserve = DefaultReserveTokens
	}
	soft, hard = limits(window, reserve, DefaultSoftRatio, DefaultHardRatio)
	return window, soft, hard
}

func (m *manager) hardLimit() int {
	_, hard := limits(m.cfg.WindowTokens, m.cfg.ReserveTokens, m.cfg.SoftRatio, m.cfg.HardRatio)
	return hard
}

// compactTarget is what a soft or hard compaction aims at: well under the soft
// trigger, so the next one comes after a real stretch of new turns rather
// than on the next call (pi compacts to keep ~20k recent tokens).
func (m *manager) compactTarget() int {
	return m.softLimit() * 2 / 3
}

// softRecompactGrowth is, in percent of the window, how much a request must
// grow after a compaction before a soft one runs again. Each soft compaction
// truncates the results that just left the verbatim tail, which changes the
// request there; running it on every call above the soft limit re-sent those
// tokens uncached on every call.
const softRecompactGrowth = 10

func (m *manager) softLimit() int {
	soft, _ := limits(m.cfg.WindowTokens, m.cfg.ReserveTokens, m.cfg.SoftRatio, m.cfg.HardRatio)
	return soft
}

// recentCount is how many trailing contents the passes must keep verbatim.
// With KeepRecentTokens set it walks back from the end until the tail holds
// that many tokens (capped at a quarter of target so a long tail cannot eat
// the whole budget), never below KeepRecentTurns.
func (m *manager) recentCount(contents []*genai.Content, tokens, target int) int {
	n := m.cfg.KeepRecentTurns
	if tokens <= 0 {
		return n
	}
	if limit := target / 4; tokens > limit {
		tokens = limit
	}
	sum, k := 0, 0
	for i := len(contents) - 1; i >= 0 && sum < tokens; i-- {
		sum += CountContents(contents[i : i+1])
		k++
	}
	if k > n {
		n = k
	}
	return n
}

// beforeModel inspects req.Contents, decides whether to compress, and
// rewrites the slice in place if so.
func (m *manager) beforeModel(ctx adk.CallbackContext, req *model.LLMRequest) (*model.LLMResponse, error) {
	return m.compressOnce(ctx, ctx.UserID(), ctx.SessionID(), req)
}

// compressOnce is the testable core of beforeModel: same behaviour but
// keyed by explicit IDs so callers don't need a real CallbackContext.
func (m *manager) compressOnce(ctx context.Context, userID, sessionID string, req *model.LLMRequest) (*model.LLMResponse, error) {
	if req == nil {
		return nil, nil
	}
	st := m.state(userID, sessionID)

	maybeMarkTaskSwitch(st, req.Contents)

	// Reuse the previous compaction, so the request prefix stays the same
	// from call to call (checkpoint.go).
	var sub substitution
	req.Contents, sub = applyCheckpoint(st, req.Contents)
	st.mu.Lock()
	st.sub = sub
	st.mu.Unlock()

	// The system instruction and the tool declarations ride along on every
	// call (~16k tokens for the coder) and no pass can shrink them, so they
	// count against the window but are subtracted from the passes' target.
	overhead := CountRequestOverhead(req)
	before := CountContents(req.Contents) + overhead
	st.lastTokenCount.Store(int64(before))

	soft, hard := m.softLimit(), m.hardLimit()
	forced := st.forceCompact.Swap(false)

	var trigger string
	switch {
	case forced:
		trigger = "forced"
	case before >= hard:
		trigger = "hard"
	case before >= soft && before-int(st.lastCompactAfter.Load()) >= m.cfg.WindowTokens*softRecompactGrowth/100:
		trigger = "soft"
	default:
		m.emit(events.EventCompressionSkipped, map[string]any{
			"tokens": before, "soft": soft, "hard": hard, "window": m.cfg.WindowTokens,
			"root_session_id": sessionID,
		})
		return nil, nil
	}
	m.compactInPlace(ctx, userID, sessionID, st, req, trigger, overhead, m.compactTarget(), m.cfg.KeepRecentTokens)
	return nil, nil
}

// compactInPlace runs the pipeline on req.Contents towards target (total
// tokens, overhead included) and rewrites them. Reports whether anything was
// removed.
func (m *manager) compactInPlace(ctx context.Context, userID, sessionID string, st *sessionState, req *model.LLMRequest, trigger string, overhead, target, keepTokens int) bool {
	soft, hard := m.softLimit(), m.hardLimit()
	before := CountContents(req.Contents) + overhead
	m.emit(events.EventCompressionStart, map[string]any{
		"trigger": trigger, "tokens_before": before, "root_session_id": sessionID,
	})
	start := time.Now()

	full := trigger != "soft"
	contentTarget := target - overhead
	keep := m.recentCount(req.Contents, keepTokens, contentTarget)
	in := append([]*genai.Content(nil), req.Contents...)
	inHashes := contentHashes(in)
	newContents, applied := m.runPipeline(ctx, st, req.Contents, full, contentTarget, keep)
	after := before
	if applied != nil {
		req.Contents = newContents
		after = CountContents(req.Contents) + overhead
		st.mu.Lock()
		sub := st.sub
		st.mu.Unlock()
		recordCheckpoint(st, in, inHashes, newContents, sub)
		st.lastCompactAfter.Store(int64(after))
		m.audit(userID, sessionID, trigger, before, after, applied)
	} else {
		applied = []string{}
	}
	m.emit(events.EventCompressionEnd, map[string]any{
		"trigger": trigger, "tokens_before": before, "tokens_after": after,
		"passes": applied, "duration_ms": time.Since(start).Milliseconds(),
		"soft": soft, "hard": hard, "window": m.cfg.WindowTokens,
		"root_session_id": sessionID,
	})
	return len(applied) > 0
}

// onModelError recovers from a context-window overflow: it compacts the
// request (full pipeline, a tighter target and a smaller tail) and calls the
// model once more, non-streamed. Any other error, a request nothing could be
// removed from, or a failed retry leaves the original error to propagate.
// The token estimate is only an estimate and a window may be misconfigured,
// so the provider's refusal is the authoritative signal.
func (m *manager) onModelError(ctx adk.CallbackContext, req *model.LLMRequest, llmErr error) (*model.LLMResponse, error) {
	if req == nil || m.cfg.LLM == nil || !IsContextOverflow(llmErr) {
		return nil, nil
	}
	userID, sessionID := ctx.UserID(), ctx.SessionID()
	return m.recoverOverflow(ctx, userID, sessionID, req)
}

func (m *manager) recoverOverflow(ctx context.Context, userID, sessionID string, req *model.LLMRequest) (*model.LLMResponse, error) {
	st := m.state(userID, sessionID)
	overhead := CountRequestOverhead(req)
	current := CountContents(req.Contents) + overhead
	// The provider just refused `current`: aim well below it, and below the
	// soft limit too in case the window is configured too large.
	target := min(m.softLimit(), current*6/10)
	keepTokens := m.cfg.KeepRecentTokens / 2
	if !m.compactInPlace(ctx, userID, sessionID, st, req, "overflow", overhead, target, keepTokens) {
		return nil, nil
	}
	var final *model.LLMResponse
	for resp, err := range m.cfg.LLM.GenerateContent(ctx, req, false) {
		if err != nil {
			return nil, nil
		}
		if resp != nil && !resp.Partial {
			final = resp
		}
	}
	return final, nil
}

// afterModel records the most recent UsageMetadata count, buffers the
// model turn so the State Log extractor sees decisions/file paths/tool
// calls (not only user prompts), and refreshes the per-session State Log
// every StateLogEvery turns.
func (m *manager) afterModel(ctx adk.CallbackContext, resp *model.LLMResponse, _ error) (*model.LLMResponse, error) {
	// ADK fires this callback for every streamed chunk, not just the
	// finished turn. Acting on partials is wrong on three counts: it
	// over-counts turns (once per token), it buffers single-token fragments
	// into the State Log transcript ("what", "L", "LM"), and — critically —
	// maybeRefreshStateLog below issues a blocking LLM call that would run
	// reentrantly while this streamed response body is still being read,
	// deadlocking the shared HTTP/2 connection to the provider (the stream
	// never drains, connection flow-control fills, both requests hang).
	// Only the final, complete response carries the full turn, so ignore
	// partials entirely.
	if resp != nil && resp.Partial {
		return nil, nil
	}
	st := m.state(ctx.UserID(), ctx.SessionID())
	st.totalTurns.Add(1)
	if resp != nil && resp.UsageMetadata != nil {
		st.lastTokenCount.Store(int64(resp.UsageMetadata.PromptTokenCount + resp.UsageMetadata.CandidatesTokenCount))
	}
	if rendered := renderModelTurn(resp); rendered != "" {
		st.mu.Lock()
		st.recentModelTurns = append(st.recentModelTurns, rendered)
		if len(st.recentModelTurns) > taskSwitchKeepUserTurns {
			st.recentModelTurns = st.recentModelTurns[len(st.recentModelTurns)-taskSwitchKeepUserTurns:]
		}
		st.mu.Unlock()
	}
	m.maybeRefreshStateLog(ctx, ctx.UserID(), ctx.SessionID(), st)
	return nil, nil
}

// renderModelTurn flattens an LLM response into a single string suitable
// for the State Log extractor: assistant text + a compact representation
// of tool calls (name + arg keys) and tool responses (name only). We
// deliberately avoid dumping full tool payloads to keep the prompt small
// and to avoid leaking secrets through the extractor.
func renderModelTurn(resp *model.LLMResponse) string {
	if resp == nil || resp.Content == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range resp.Content.Parts {
		if p == nil {
			continue
		}
		if p.Text != "" {
			b.WriteString(strings.TrimSpace(p.Text))
			b.WriteByte('\n')
		}
		if p.FunctionCall != nil {
			keys := make([]string, 0, len(p.FunctionCall.Args))
			for k := range p.FunctionCall.Args {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			fmt.Fprintf(&b, "tool_call: %s(%s)\n", p.FunctionCall.Name, strings.Join(keys, ","))
		}
		if p.FunctionResponse != nil {
			fmt.Fprintf(&b, "tool_response: %s\n", p.FunctionResponse.Name)
		}
	}
	return strings.TrimSpace(b.String())
}

// emit pushes an event onto the configured bus (no-op when nil).
func (m *manager) emit(name string, payload map[string]any) {
	if m.cfg.EventBus == nil {
		return
	}
	m.cfg.EventBus.Emit(name, payload)
}

// runPipeline applies passes in order. Returns (newContents, appliedPassNames)
// or (nil, nil) when no pass altered the conversation.
//
// target is the token budget for the contents alone (the request overhead
// already subtracted); keep is the verbatim tail length in contents.
func (m *manager) runPipeline(ctx context.Context, st *sessionState, contents []*genai.Content, includeSummariser bool, target, keep int) ([]*genai.Content, []string) {
	var applied []string
	soft := target
	cur := contents

	step := func(name string, p Pass) {
		before := CountContents(cur)
		next := p(cur, keep)
		if next == nil {
			next = cur
		}
		if CountContents(next) < before {
			applied = append(applied, name)
		}
		cur = next
	}

	step("dedupe_tool_calls", PassDedupeToolCalls)
	if CountContents(cur) <= soft {
		return finalize(cur, applied)
	}
	step("truncate_tool_results", PassTruncateToolResults(m.cfg.ToolResultMaxBytes))
	if CountContents(cur) <= soft {
		return finalize(cur, applied)
	}
	step("drop_unused_skills", PassDropUnusedSkills)
	if CountContents(cur) <= soft || !includeSummariser {
		return finalize(cur, applied)
	}

	// Build a cache-aware summariser keyed on the exact middle slice
	// the pass will see, and inject the State Log digest as prefix.
	summarise := m.cachedSummariser(ctx, st, cur, keep)
	logPrefix := ""
	st.stateLog.mu.Lock()
	logPrefix = st.stateLog.log.renderForPrompt()
	st.stateLog.mu.Unlock()
	step("summarize_middle", PassSummarizeMiddle(m.cfg.KeepHeadTurns, summarise, logPrefix))
	return finalize(cur, applied)
}

func finalize(cur []*genai.Content, applied []string) ([]*genai.Content, []string) {
	if len(applied) == 0 {
		return nil, nil
	}
	return cur, applied
}

// cachedSummariser wraps the configured LLM with a per-session LRU keyed
// on the (head, recent, middle) tuple about to be summarised.
func (m *manager) cachedSummariser(ctx context.Context, st *sessionState, cur []*genai.Content, keep int) func(string) (string, error) {
	base := m.summariser(ctx, st)
	if base == nil || st == nil || st.sumCache == nil {
		return base
	}
	_, middle, _ := SplitMiddle(cur, m.cfg.KeepHeadTurns, keep)
	if middle == nil {
		return base
	}
	key := summaryKey(middle, m.cfg.KeepHeadTurns, keep)
	return func(text string) (string, error) {
		if cached, ok := st.sumCache.get(key); ok {
			return cached, nil
		}
		out, err := base(text)
		if err == nil && out != "" {
			st.sumCache.put(key, out)
		}
		return out, err
	}
}

// summariser returns a closure that asks the configured LLM to summarise
// the dropped middle. Returns nil if no LLM is configured.
func (m *manager) summariser(ctx context.Context, st *sessionState) func(string) (string, error) {
	if m.cfg.LLM == nil {
		return nil
	}
	return func(text string) (string, error) {
		req := &model.LLMRequest{
			Contents: []*genai.Content{
				{Role: "user", Parts: []*genai.Part{{Text: summariserPrompt + "\n\n" + text}}},
			},
		}
		start := time.Now()
		seq := m.cfg.LLM.GenerateContent(ctx, req, false)
		var out string
		var last *model.LLMResponse
		for resp, err := range seq {
			if err != nil {
				return "", err
			}
			if resp == nil {
				continue
			}
			if !resp.Partial {
				last = resp
			}
			if resp.Content == nil {
				continue
			}
			for _, p := range resp.Content.Parts {
				out += p.Text
			}
		}
		m.emitSummaryUsage(ctx, st, last, time.Since(start))
		return out, nil
	}
}

// SummaryAgent is the agent name the summariser's model calls are reported
// under: they are real model calls, outside any agent's callbacks, and used to
// be counted nowhere.
const SummaryAgent = "compaction"

// emitSummaryUsage reports a summariser call as an after_model event, the
// event usage counters (the web UI's turn usage, the Harbor adapter) read.
func (m *manager) emitSummaryUsage(ctx context.Context, st *sessionState, resp *model.LLMResponse, d time.Duration) {
	if resp == nil || resp.UsageMetadata == nil {
		return
	}
	payload := map[string]any{"agent": SummaryAgent, "response": resp, "duration": d}
	if st != nil {
		payload["user_id"], payload["session_id"], payload["root_session_id"] = st.userID, st.sessionID, st.sessionID
	}
	// A sub-agent's session is agenttool's per-call one: tag the turn's
	// user-facing session so the web UI counts it for the right chat.
	if root := events.RootSessionFromContext(ctx); root != "" {
		payload["root_session_id"] = root
	}
	u := resp.UsageMetadata
	payload["usage"] = map[string]any{
		"prompt_tokens":     int64(u.PromptTokenCount),
		"candidates_tokens": int64(u.CandidatesTokenCount),
		"total_tokens":      int64(u.TotalTokenCount),
	}
	m.emit(events.EventAfterModel, payload)
}

// maybeRefreshStateLog runs the State Log extractor when the per-session
// turn counter exceeds StateLogEvery (or whenever a forced compaction was
// requested). Best-effort: failures are silent and never block the loop.
func (m *manager) maybeRefreshStateLog(ctx context.Context, userID, sessionID string, st *sessionState) {
	llm := m.cfg.StateLogLLM
	if llm == nil {
		llm = m.cfg.LLM
	}
	if llm == nil {
		return
	}
	st.stateLog.mu.Lock()
	st.stateLog.turnsSince++
	due := st.stateLog.turnsSince >= m.cfg.StateLogEvery || st.forceCompact.Load()
	st.stateLog.mu.Unlock()
	if !due {
		return
	}
	// Claim the refresh slot for this session. If one is already running we
	// skip: turnsSince stays at/above the threshold, so the next turn after
	// the in-flight refresh completes will trigger a fresh one.
	if !st.stateLogRefreshing.CompareAndSwap(false, true) {
		return
	}
	transcript := m.stateLogDelta(st)
	if transcript == "" {
		st.stateLogRefreshing.Store(false)
		st.stateLog.mu.Lock()
		st.stateLog.turnsSince = 0
		st.stateLog.mu.Unlock()
		return
	}
	// We are committing to a refresh; reset the counter now so turns that
	// arrive while the extractor runs count toward the next one.
	st.stateLog.mu.Lock()
	st.stateLog.turnsSince = 0
	st.stateLog.mu.Unlock()

	// Run the extractor on a DETACHED goroutine. It makes a blocking LLM
	// call; doing that on the live turn's goroutine (which, when streaming,
	// is mid-read of the response body) reentrantly deadlocks the shared
	// HTTP/2 connection to the provider. A fresh, timeout-bounded context
	// keeps it alive past the turn that spawned it without leaking forever.
	m.refreshWG.Add(1)
	go func() {
		defer m.refreshWG.Done()
		defer st.stateLogRefreshing.Store(false)
		bgctx, cancel := context.WithTimeout(context.Background(), stateLogRefreshTimeout)
		defer cancel()
		delta := extractStateLog(bgctx, llm, transcript)
		st.stateLog.mu.Lock()
		defer st.stateLog.mu.Unlock()
		if delta != nil {
			st.stateLog.log.merge(delta)
		}
		st.stateLog.log.TurnCount = int(st.totalTurns.Load())
		_ = persistStateLog(m.cfg.StateLogPathFunc(userID, sessionID), &st.stateLog.log)
	}()
}

// stateLogDelta renders the conversation slice fed to the State Log
// extractor. We buffer the last few user prompts (via maybeMarkTaskSwitch)
// and the last few model responses (via afterModel), then interleave them
// so the extractor sees decisions, file paths and tool names — not only
// user questions. Returns an empty string when nothing has been buffered
// yet.
func (m *manager) stateLogDelta(st *sessionState) string {
	st.mu.Lock()
	users := append([]string(nil), st.recentUserTurns...)
	models := append([]string(nil), st.recentModelTurns...)
	st.mu.Unlock()
	if len(users) == 0 && len(models) == 0 {
		return ""
	}
	// Cap each side to keep the call cheap.
	if len(users) > taskSwitchKeepUserTurns {
		users = users[len(users)-taskSwitchKeepUserTurns:]
	}
	if len(models) > taskSwitchKeepUserTurns {
		models = models[len(models)-taskSwitchKeepUserTurns:]
	}
	var b strings.Builder
	// Interleave user[i] then model[i] so the extractor reads each
	// question with its corresponding answer; trailing items from the
	// longer slice are appended after.
	n := len(users)
	if len(models) > n {
		n = len(models)
	}
	for i := 0; i < n; i++ {
		if i < len(users) {
			b.WriteString("user: ")
			b.WriteString(users[i])
			b.WriteString("\n")
		}
		if i < len(models) {
			b.WriteString("assistant: ")
			b.WriteString(models[i])
			b.WriteString("\n")
		}
	}
	return b.String()
}

// summariserPrompt asks for a checkpoint the agent can resume from, not a
// recap: the middle it summarises is about to leave the context for good.
// The section list follows Pi's compaction summary. A transcript that starts
// with an earlier checkpoint (a previous compaction) is updated, not
// re-summarised, so repeated compactions do not lose the oldest facts.
const summariserPrompt = `The transcript below is the earlier part of an agent session. It is about to be removed from the agent's context; the agent will continue the work from your summary alone.
Write a checkpoint summary with these sections (omit a section that would be empty):
## Goal
What the user asked for, in their terms.
## Constraints and preferences
Requirements, rules and preferences the user stated.
## Progress
- Done: what was completed.
- In progress: what was being worked on when the transcript ends.
- Blocked: what failed or is waiting, and why.
## Key decisions
Choices made and the reason for each.
## Next steps
What remains to do, in order.
## Critical context
Exact values the agent must not lose: identifiers, commands, error messages, numbers, URLs.
## Files
Paths read and paths modified (say which).
If the transcript starts with an earlier checkpoint summary, update it with the new material instead of summarising it again.
Drop small talk, intermediate reasoning and verbose tool output. Stay under 600 words.`

// audit appends a structured entry to the per-session memory file.
func (m *manager) audit(userID, sessionID, trigger string, before, after int, applied []string) {
	path := m.cfg.AuditPathFunc(userID, sessionID)
	if path == "" {
		return
	}
	entry := fmt.Sprintf("## compression event\n- trigger: %s\n- tokens_before: %d\n- tokens_after: %d\n- passes: %v\n", trigger, before, after, applied)
	_ = appendMemory(path, entry)
}

func appendMemory(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(text + "\n")
	return err
}
