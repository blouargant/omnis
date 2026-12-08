package main

import (
	"context"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	toolkitagent "github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/llm"
	fstools "github.com/blouargant/omnis/core/tools"
	"github.com/blouargant/omnis/internal/bg"
	"github.com/blouargant/omnis/internal/compress"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
	"github.com/blouargant/omnis/internal/teammates"
)

// sessionRunGuard ensures at most one runner.Run call is in flight per session.
// Both handleMessages (user turns) and pushManager (background turns) acquire
// the guard before calling the runner, so they never race each other.
type sessionRunGuard struct {
	m sync.Map // sessionID → chan struct{} (buffered capacity 1)
}

func newSessionRunGuard() *sessionRunGuard { return &sessionRunGuard{} }

func (g *sessionRunGuard) acquire(sessionID string) (release func()) {
	v, _ := g.m.LoadOrStore(sessionID, make(chan struct{}, 1))
	sem := v.(chan struct{})
	sem <- struct{}{} // blocks until any concurrent turn finishes
	return func() { <-sem }
}

// acquireCtx is acquire that can be abandoned if ctx is cancelled while parked
// behind a long-running turn. Returns ok=false without acquiring when ctx is
// done (session deleted / server shutdown), so a watcher/scheduler goroutine
// isn't stuck waiting for a turn it will then no-op on anyway.
func (g *sessionRunGuard) acquireCtx(ctx context.Context, sessionID string) (release func(), ok bool) {
	v, _ := g.m.LoadOrStore(sessionID, make(chan struct{}, 1))
	sem := v.(chan struct{})
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, true
	case <-ctx.Done():
		return func() {}, false
	}
}

// tryAcquire attempts to acquire the per-session guard without blocking.
// Returns (release, true) on success; (no-op, false) when another goroutine
// already holds the guard for this session — callers should skip and try
// again later instead of blocking. Used by the idle-rebind scanner to avoid
// tearing down an Instance that is mid-stream.
func (g *sessionRunGuard) tryAcquire(sessionID string) (release func(), ok bool) {
	v, _ := g.m.LoadOrStore(sessionID, make(chan struct{}, 1))
	sem := v.(chan struct{})
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, true
	default:
		return func() {}, false
	}
}

// busy reports (best-effort, non-blocking) whether a turn is currently in flight
// for sessionID — i.e. the guard is held. Used to let a steer note be enqueued
// for a background/spawned turn that has no liveTurn buffer: the squad's steering
// plugin drains SteerStore at the next model boundary regardless of how the turn
// was started.
func (g *sessionRunGuard) busy(sessionID string) bool {
	v, ok := g.m.Load(sessionID)
	if !ok {
		return false
	}
	return len(v.(chan struct{})) > 0
}

// pushMsg is one multiplexed /api/events payload: a named event plus the
// session id it concerns. "mailbox_push" signals a completed background turn;
// "session_created"/"session_deleted"/"session_renamed" keep other open
// browsers' sidebars in sync with session-list changes.
type pushMsg struct {
	Event string
	SID   string
	// Text carries an optional payload (e.g. a short reply preview for the
	// chat_reply event); empty for events that only need the session id.
	Text string
	// Client is the id of the browser that ORIGINATED the turn this event
	// concerns (chat_reply only), serialised as the SSE data field's "client_id".
	// Empty for a turn no browser started (spawned/scheduled/mailbox/A2A), which
	// every client should act on. A browser uses it to tell its own completed turn
	// apart from one another of the user's devices started — without it, every
	// connected browser treats a session it is not currently displaying as "away"
	// and raises an OS notification.
	Client string
	// Data carries an optional structured payload merged into the SSE data object
	// alongside session_id (e.g. the context_usage / turn_usage frames delivered
	// for a background turn, which has no per-turn SSE stream). Nil for most events.
	Data map[string]any
	// Owner is the login (cookie identity mode) this event concerns: the owning
	// session's UserID for a session-scoped event, or an explicit owner passed to
	// broadcastOwned for a session-less event (collections_changed,
	// schedule_changed, a post-delete session_deleted). Empty means "not cookie
	// mode" or "no owner to scope to" — see pushVisible.
	Owner string
}

// sessionPushBroadcaster holds per-session channels that fire whenever a
// background turn completes for that session (used by the /events SSE endpoint).
type sessionPushBroadcaster struct {
	mu   sync.RWMutex
	subs map[string]map[chan struct{}]struct{}
	// all holds multiplexed subscribers that want push notifications for every
	// session over a single connection (each receives the notifying session id
	// plus the event name). This lets one client hold ONE SSE connection for all
	// its open sessions instead of one per session — which would otherwise
	// exhaust the browser's ~6-per-host HTTP/1.1 connection limit and stall
	// further requests.
	all map[chan pushMsg]struct{}
	// ownerOf resolves a session id to its owning login (cookie identity mode).
	// Set once at boot (main.go, wired to Registry.Snapshot); nil outside cookie
	// mode, in which case resolveOwner always returns "".
	ownerOf func(sid string) string
}

func newSessionPushBroadcaster() *sessionPushBroadcaster {
	return &sessionPushBroadcaster{
		subs: make(map[string]map[chan struct{}]struct{}),
		all:  make(map[chan pushMsg]struct{}),
	}
}

func (b *sessionPushBroadcaster) subscribe(sessionID string) chan struct{} {
	ch := make(chan struct{}, 4)
	b.mu.Lock()
	if b.subs[sessionID] == nil {
		b.subs[sessionID] = make(map[chan struct{}]struct{})
	}
	b.subs[sessionID][ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *sessionPushBroadcaster) unsubscribe(sessionID string, ch chan struct{}) {
	b.mu.Lock()
	if m, ok := b.subs[sessionID]; ok {
		delete(m, ch)
	}
	b.mu.Unlock()
}

// subscribeAll registers a multiplexed subscriber that receives a pushMsg for
// every session event. Used by the single /api/events stream.
func (b *sessionPushBroadcaster) subscribeAll() chan pushMsg {
	ch := make(chan pushMsg, 16)
	b.mu.Lock()
	b.all[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *sessionPushBroadcaster) unsubscribeAll(ch chan pushMsg) {
	b.mu.Lock()
	delete(b.all, ch)
	b.mu.Unlock()
}

// notify signals both the per-session subscribers (the legacy
// /sessions/:id/events route) and every multiplexed /api/events subscriber that
// a background turn completed for sessionID (a "mailbox_push").
func (b *sessionPushBroadcaster) notify(sessionID string) {
	b.mu.RLock()
	for ch := range b.subs[sessionID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	b.mu.RUnlock()
	b.broadcast("mailbox_push", sessionID)
}

// broadcast sends a named event carrying sessionID to every multiplexed
// /api/events subscriber so other open browsers stay in sync. Used for
// session-list changes (created/deleted/renamed); the per-session subs are
// untouched because they only understand mailbox_push.
func (b *sessionPushBroadcaster) broadcast(event, sessionID string) {
	b.broadcastWithText(event, sessionID, "")
}

// broadcastWithText is broadcast plus an optional text payload (carried on
// pushMsg.Text and serialised as the SSE data field's "text"). Used by
// chat_reply to ship a short reply preview to every open browser so an
// OS notification can show the first lines of the answer.
func (b *sessionPushBroadcaster) broadcastWithText(event, sessionID, text string) {
	b.broadcastFrom(event, sessionID, text, "")
}

// broadcastFrom is broadcastWithText plus the id of the browser that originated
// the turn (see pushMsg.Client). An empty clientID means "no browser origin", so
// every client acts on the event — which is what broadcastWithText delegates.
func (b *sessionPushBroadcaster) broadcastFrom(event, sessionID, text, clientID string) {
	owner := b.resolveOwner(sessionID)
	b.mu.RLock()
	for ch := range b.all {
		select {
		case ch <- pushMsg{Event: event, SID: sessionID, Text: text, Client: clientID, Owner: owner}:
		default:
		}
	}
	b.mu.RUnlock()
}

// broadcastData is broadcast plus a structured JSON payload merged into the SSE
// data object (alongside session_id). Used to deliver live usage frames
// (context_usage / turn_usage) for background/injected turns, which have no
// per-turn SSE stream, over the multiplexed /api/events channel so an open (or
// remoteBusy) session's context ring + budget update live.
func (b *sessionPushBroadcaster) broadcastData(event, sessionID string, data map[string]any) {
	owner := b.resolveOwner(sessionID)
	b.mu.RLock()
	for ch := range b.all {
		select {
		case ch <- pushMsg{Event: event, SID: sessionID, Data: data, Owner: owner}:
		default:
		}
	}
	b.mu.RUnlock()
}

// resolveOwner resolves sid to its owning login via ownerOf. Returns "" (no
// scoping) when sid is empty or no ownerOf resolver is wired (not cookie mode).
func (b *sessionPushBroadcaster) resolveOwner(sid string) string {
	if sid == "" || b.ownerOf == nil {
		return ""
	}
	return b.ownerOf(sid)
}

// broadcastOwned sends a session-less (or already-deleted-session) event to one
// owner's browsers only. owner "" ⇒ global (every subscriber receives it — see
// pushVisible). Used for collections_changed / schedule_changed and
// session_deleted (sent after the registry entry, and so its normal owner
// resolution via resolveOwner, is already gone).
func (b *sessionPushBroadcaster) broadcastOwned(event, sid, owner string) {
	b.mu.RLock()
	for ch := range b.all {
		select {
		case ch <- pushMsg{Event: event, SID: sid, Owner: owner}:
		default:
		}
	}
	b.mu.RUnlock()
}

// broadcastOwnedData is broadcastOwned plus a structured payload (pushMsg.Data,
// merged into the SSE data object). Used by the collection memory routes'
// memory_changed event, which concerns the caller and no session.
func (b *sessionPushBroadcaster) broadcastOwnedData(event, sid, owner string, data map[string]any) {
	b.mu.RLock()
	for ch := range b.all {
		select {
		case ch <- pushMsg{Event: event, SID: sid, Owner: owner, Data: data}:
		default:
		}
	}
	b.mu.RUnlock()
}

// pushVisible decides whether a push event reaches a subscriber. login ""
// (not cookie mode) receives everything. In cookie mode an event naming an
// owner goes only to that owner; a session-less, owner-less event goes to
// everyone (update_available, config reload) — but a SESSION-scoped event
// whose owner could not be resolved (Owner == "" but SID != "") is withheld
// rather than shown to every subscriber, since an unknown owner must not
// default to "visible to all".
func pushVisible(login string, m pushMsg) bool {
	if login == "" {
		return true
	}
	if m.Owner != "" {
		return m.Owner == login
	}
	return m.SID == ""
}

// pushManager starts one background goroutine per active session that polls
// the leader mailbox. When a cross-session message arrives it injects a
// synthetic runner turn so the agent can process and reply to it.
type pushManager struct {
	guard     *sessionRunGuard
	bcast     *sessionPushBroadcaster
	mu        sync.Mutex
	cancels   map[string]context.CancelFunc
	watchFn   func(ctx context.Context, userID, sessionID string, onMessage func(from, body string))
	watchBgFn func(ctx context.Context, userID, sessionID string, onNotify func([]bg.Notification))
	// activeWake controls whether a completed background task injects a synthetic
	// turn (model reacts) or merely fires a UI toast (passive). Set from
	// OMNIS_TASK_NOTIFY. The bg watcher always drains either way so the queue
	// never wedges at its buffer limit.
	activeWake bool
	// injectMailbox runs a received mailbox message as a turn; pm.inject in
	// production (a seam so tests can observe the deps a watcher was given).
	injectMailbox func(ctx context.Context, d serverDeps, sessionID, userID, from, body string)
}

func newPushManager(
	guard *sessionRunGuard,
	bcast *sessionPushBroadcaster,
	watchFn func(ctx context.Context, userID, sessionID string, onMessage func(from, body string)),
	watchBgFn func(ctx context.Context, userID, sessionID string, onNotify func([]bg.Notification)),
	activeWake bool,
) *pushManager {
	pm := &pushManager{
		guard:      guard,
		bcast:      bcast,
		cancels:    make(map[string]context.CancelFunc),
		watchFn:    watchFn,
		watchBgFn:  watchBgFn,
		activeWake: activeWake,
	}
	pm.injectMailbox = pm.inject
	return pm
}

// Watch starts watching the mailbox for sessionID. Subsequent calls for the
// same sessionID are no-ops. rootCtx should be the server's root context.
func (pm *pushManager) Watch(rootCtx context.Context, d serverDeps, sessionID, userID string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if _, already := pm.cancels[sessionID]; already {
		return
	}
	ctx, cancel := context.WithCancel(rootCtx)
	pm.cancels[sessionID] = cancel

	pm.watchFn(ctx, userID, sessionID, func(from, body string) {
		pm.injectMailbox(ctx, d, sessionID, userID, from, body)
	})
	if pm.watchBgFn != nil {
		pm.watchBgFn(ctx, userID, sessionID, func(batch []bg.Notification) {
			pm.injectNotification(ctx, d, sessionID, userID, batch)
		})
	}
}

// Stop cancels the watcher for sessionID (call on session deletion).
func (pm *pushManager) Stop(sessionID string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if cancel, ok := pm.cancels[sessionID]; ok {
		cancel()
		delete(pm.cancels, sessionID)
	}
}

// inject runs a synthetic agent turn for a received cross-session mailbox
// message. The turn is driven through the Omnis routing dispatch loop
// (injectTurnRouted): a freshly-started session is pinned to the router, so the
// router routes the message to the proper squad; that squad then owns the
// exchange. Because the sender is another live session waiting on this reply,
// the answering squad is given a MANDATORY directive to reply via its mailbox —
// a missing reply would strand the sender's workflow.
func (pm *pushManager) inject(ctx context.Context, d serverDeps, sessionID, userID, from, body string) {
	// Cookie mode: a message from another user's session must never run as a
	// turn here — it would execute with THIS owner's platform token.
	if !mailboxSenderAllowed(d, userID, from) {
		log.Printf("server: dropped cross-user mailbox message for session %s (sender %q)", sessionID, from)
		return
	}
	// The clean record of the message. This is also the view the router sees when
	// it routes: the router has no reply duty, so it must not be shown the reply
	// directive below (it would try to act on it).
	message := fmt.Sprintf("[mailbox] Cross-session message received:\nFrom: %s\nBody: %s", from, body)
	// The answering squad additionally gets the imperative reply directive. The
	// squad root always carries the teammate mailbox tools, so `teammate_tell` /
	// `teammate_ask` addressed to `from` reach the sender's inbox (delivered to
	// them as their own injected turn), enabling both the reply and any follow-up
	// exchange needed to finish the task.
	answer := message + fmt.Sprintf(
		"\n\n[REQUIRED ACTION — do not skip] This message came from another session (%q) that is BLOCKED waiting for your answer. "+
			"When the task is done you MUST send your result back to the sender by calling `teammate_tell` with to=%q "+
			"(use `teammate_ask` with the same `to` if you still need information from them). "+
			"Do NOT end your turn without delivering that reply: the sender's workflow cannot continue until it arrives. "+
			"You may exchange as many messages with %q as the task requires.",
		from, from, from)
	// replyTo=from arms the host-side reply backstop: if the answering squad does
	// not itself send a mailbox reply during the turn, the host forwards the reply
	// to `from` once, so the sender's workflow is never stranded on a missed reply.
	// The message did not come from the user: its turn may read the
	// collection's memory but not write it.
	pm.injectTurnOpts(ctx, d, sessionID, userID, injectOpts{
		AnswerPrompt: answer, RouterPrompt: message, SSEEvent: "mailbox_push", ReplyTo: from,
		MemoryReadOnly: memoryReadOnlyFor("mailbox"),
		NoSignIn:       signInDisabledFor("mailbox"),
	})
}

// injectNotification delivers a batch of completed/streamed background-task
// notifications. With active wake it injects a synthetic turn so the model
// reacts to the result; otherwise it just fires a UI toast (the result stays
// readable via task_output). The bg watcher has already drained the queue, so
// either path keeps it from wedging.
func (pm *pushManager) injectNotification(ctx context.Context, d serverDeps, sessionID, userID string, batch []bg.Notification) {
	if ctx.Err() != nil || len(batch) == 0 {
		return
	}
	if !pm.activeWake {
		pm.bcast.broadcast("task_notification", sessionID)
		return
	}
	// A task's output is not the user's words: the turn may read the
	// collection's memory but not write it.
	text := bg.FormatBatch(batch)
	pm.injectTurnOpts(ctx, d, sessionID, userID, injectOpts{
		AnswerPrompt: text, RouterPrompt: text, SSEEvent: "task_notification",
		MemoryReadOnly: memoryReadOnlyFor("background"),
		NoSignIn:       signInDisabledFor("background"),
	})
}

// injectTurn runs a synthetic, run-guarded agent turn carrying prompt, persists
// the reply, and fires the given SSE event so open UI tabs refresh. Shared by
// the background-task, scheduler, and spawned-task delivery paths (which have no
// separate router-view / answering-view of the prompt).
// injectTurn returns the assistant reply text so callers that want to act on the
// result (e.g. a spawned task delivering its result back to the originating
// session) can, without re-reading the transcript.
func (pm *pushManager) injectTurn(ctx context.Context, d serverDeps, sessionID, userID, prompt, sseEvent string) string {
	// No ReplyTo — these paths (spawned tasks, scheduler) have no cross-session
	// sender to reply to, so the backstop is inert.
	return pm.injectTurnOpts(ctx, d, sessionID, userID, injectOpts{
		AnswerPrompt: prompt, RouterPrompt: prompt, SSEEvent: sseEvent,
	})
}

// injectScheduledTurn is injectTurn for a scheduled routine or a /loop run:
// unattended, so it never raises an MCP OAuth sign-in card.
func (pm *pushManager) injectScheduledTurn(ctx context.Context, d serverDeps, sessionID, userID, prompt string) string {
	return pm.injectTurnOpts(ctx, d, sessionID, userID, injectOpts{
		AnswerPrompt: prompt, RouterPrompt: prompt, SSEEvent: "schedule_run",
		NoSignIn: signInDisabledFor("schedule"),
	})
}

// recordInjectedUsage accumulates one model call's usage for a background/injected
// turn (into acc, freezing the agent's prices) and broadcasts live context_usage +
// turn_usage frames on the multiplexed /api/events stream — a background turn has
// no per-turn SSE stream, so this is how an open (or remoteBusy) session's context
// ring + budget update while it runs. Called only for the answering root agent
// from its session-scoped ADK stream (never the shared bus), so concurrent turns
// on other sessions cannot contaminate it.
func (pm *pushManager) recordInjectedUsage(sessionID, agent string, prompt, output, cacheRead, cacheCreate int64, acc map[string]sessions.TokenUsage, priceFor func(string) agentPrices, rootCfg toolkitagent.RuntimeAgentConfig) {
	if agent == "" {
		return
	}
	pr := priceFor(agent)
	e := acc[agent]
	e.Prompt += prompt
	e.Output += output
	e.CacheRead += cacheRead
	e.CacheCreate += cacheCreate
	if pr.in > 0 || pr.out > 0 {
		e.InPricePerM, e.OutPricePerM = pr.in, pr.out
		e.CacheReadPricePerM, e.CacheCreatePricePerM = pr.cacheRead, pr.cacheCreate
	}
	acc[agent] = e
	if pm.bcast == nil {
		return
	}
	pm.bcast.broadcastData("turn_usage", sessionID, map[string]any{
		"agent":                    agent,
		"prompt_tokens":            prompt,
		"output_tokens":            output,
		"cache_read_tokens":        cacheRead,
		"cache_create_tokens":      cacheCreate,
		"in_price_per_m":           pr.in,
		"out_price_per_m":          pr.out,
		"cache_read_price_per_m":   pr.cacheRead,
		"cache_create_price_per_m": pr.cacheCreate,
	})
	// The latest prompt size IS the current context-window fill, drawn against
	// the answering root's own window and the thresholds compression acts on
	// (the same basis as the live interactive stream and usage-estimate).
	window, soft, hard := compress.Limits(rootCfg.CompactionWindow(), rootCfg.CompressionReserve())
	pm.bcast.broadcastData("context_usage", sessionID, map[string]any{
		"tokens_used":   int(prompt),
		"soft_limit":    soft,
		"hard_limit":    hard,
		"window_tokens": window,
	})
}

// injectTurnRouted runs a synthetic, run-guarded turn through the Omnis routing
// dispatch loop and persists the reply. It starts at the session's pinned squad
// (meta.Squad): a freshly-started session is pinned to the router, so the router
// routes the message to the proper squad; an already-routed session runs its
// pinned squad directly with no re-route (one hop — byte-identical to a direct
// Runner.Run). This is what lets an inbound cross-session message reach the right
// squad even though the router "has the hand" at session start.
//
// answerPrompt is what every answering (non-router) squad receives; routerPrompt
// is the clean text-only view the router sees when deciding where to route (the
// router has no mailbox/file tools, so it must not see reply directives or
// attachment notes). For every caller but the mailbox they are identical. The
// clean routerPrompt is what gets persisted as the session's user turn.
//
// replyTo, when non-empty (the mailbox path), is the sender's friendly session
// name and arms the host-side reply backstop: if the answering squad did not
// itself call teammate_tell/teammate_ask during the turn, the host forwards the
// turn's reply to that sender exactly once (see sendMailboxBackstop), so a
// workflow-critical reply is never dropped just because the model forgot to send
// it. A squad that did reply/interact suppresses the backstop (no double reply).
func (pm *pushManager) injectTurnRouted(ctx context.Context, d serverDeps, sessionID, userID, answerPrompt, routerPrompt, sseEvent, replyTo string) string {
	return pm.injectTurnOpts(ctx, d, sessionID, userID, injectOpts{
		AnswerPrompt: answerPrompt, RouterPrompt: routerPrompt, SSEEvent: sseEvent, ReplyTo: replyTo,
	})
}

// injectOpts describes one injected turn. PersistPrompt is the user text saved
// in the transcript; it defaults to RouterPrompt.
type injectOpts struct {
	AnswerPrompt, RouterPrompt, PersistPrompt, SSEEvent, ReplyTo string
	// SkipIfArchived drops the turn (without running or re-pinning) when the
	// session is archived by the time the run guard is held. Only the
	// durable-question resume sets it: a session archived between the last
	// answer and the resume must never run an agent turn.
	SkipIfArchived bool
	// MemoryReadOnly runs the turn with a read-only collection memory
	// (agent.WithMemoryReadOnly): set for turns the user did not start (see
	// memoryReadOnlyFor).
	MemoryReadOnly bool
	// NoSignIn runs the turn without MCP OAuth sign-in cards
	// (mcp.WithoutSignIn): set for unattended turns (see signInDisabledFor).
	NoSignIn bool
}

// skipInjected reports whether an injected turn must not run: the session is
// unknown, or it is archived and the caller opted into SkipIfArchived. Called
// with the run guard held, before any re-pin.
func skipInjected(reg *sessions.Registry, sessionID string, o injectOpts) bool {
	return injectSkipReason(reg, sessionID, o) != ""
}

// injectSkipReason is skipInjected with the reason, "" when the turn may run.
func injectSkipReason(reg *sessions.Registry, sessionID string, o injectOpts) string {
	archived, ok := reg.IsArchived(sessionID)
	switch {
	case !ok:
		return "session no longer exists"
	case o.SkipIfArchived && archived:
		return "session is archived"
	}
	return ""
}

// abortInjected ends an injected turn that returns before running. For a turn
// that opted into SkipIfArchived (a durable-question resume, whose stored
// questions are already gone, or an MCP event delivery) the web UI was told the
// turn started, so the failure is logged (spec §7) and the completion event is
// sent anyway: the open tab clears its
// processing state (endRemoteBusy) instead of spinning until reloaded. Other
// callers keep their silent early return.
func (pm *pushManager) abortInjected(sessionID string, o injectOpts, reason string) {
	if !o.SkipIfArchived {
		return
	}
	log.Printf("server: injected turn for session %s did not run: %s", sessionID, reason)
	if pm.bcast == nil {
		return
	}
	if o.SSEEvent == "mailbox_push" {
		pm.bcast.notify(sessionID)
	} else if o.SSEEvent != "" {
		pm.bcast.broadcast(o.SSEEvent, sessionID)
	}
}

// turnContext decorates an injected turn's context. It tags the run's bus
// events with the real session id so a concurrent interactive turn on another
// session filters them out (the event bus is process-wide; this path reads its
// OWN usage from the session-scoped ADK stream, so the tag only protects other
// sessions' streams), and hands the session owner's live platform token to
// shell tools — nil in single-user mode or cookie mode with no live token.
func turnContext(ctx context.Context, d serverDeps, sessionID, userID string) context.Context {
	ctx = events.WithRootSession(ctx, sessionID)
	return fstools.WithShellEnv(ctx, d.shellEnvFor(userID))
}

// injectedTurnContext applies an injected turn's guards to ctx: a read-only
// collection memory, the injected-text label for the auto-mode judge, and no
// MCP OAuth sign-in card for an unattended turn.
func injectedTurnContext(ctx context.Context, o injectOpts, hidden bool) context.Context {
	if o.MemoryReadOnly || hidden {
		ctx = toolkitagent.WithMemoryReadOnly(ctx)
	}
	if o.MemoryReadOnly {
		// Content-bearing unattended kinds: the auto-mode classifier must not
		// treat the injected text as the user's words.
		ctx = toolkitagent.WithInjectedTurn(ctx, o.AnswerPrompt)
	}
	if o.NoSignIn {
		ctx = mcpcfg.WithoutSignIn(ctx)
	}
	return ctx
}

// injectTurnOpts is the body of injectTurnRouted, taking its inputs as an
// options struct so a caller (the durable-question resume) can persist a user
// text that differs from the model prompt.
func (pm *pushManager) injectTurnOpts(ctx context.Context, d serverDeps, sessionID, userID string, o injectOpts) (reply string) {
	if o.PersistPrompt == "" {
		o.PersistPrompt = o.RouterPrompt
	}
	if ctx.Err() != nil {
		pm.abortInjected(sessionID, o, "server shutting down")
		return ""
	}

	// This drives a full agent turn synchronously in a detached watcher/scheduler/
	// spawn goroutine (no gin.Recovery around it), so a panic in any tool/plugin
	// would otherwise crash the whole process, killing every session's in-flight
	// work. Recover, log, and return the (empty) reply so the injected turn fails
	// in isolation. Named return `reply` is left "" on panic.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("server: recovered panic in injected turn for session %s: %v\n%s", sessionID, r, debug.Stack())
			pm.abortInjected(sessionID, o, "the turn panicked")
			reply = ""
		}
	}()

	// Serialize with any concurrent user turn for this session. Use the
	// ctx-aware acquire so a watcher/scheduler goroutine parked behind a long
	// turn can be cancelled promptly (session deleted / server shutdown) instead
	// of waiting for that turn to finish only to no-op on the ctx check.
	release, ok := pm.guard.acquireCtx(ctx, sessionID)
	if !ok {
		pm.abortInjected(sessionID, o, "cancelled while waiting for the session (shutdown or session ended)")
		return ""
	}
	defer release()

	meta, ok := d.Registry.Get(sessionID)
	if reason := injectSkipReason(d.Registry, sessionID, o); !ok || reason != "" {
		if reason == "" {
			reason = "session no longer exists"
		}
		pm.abortInjected(sessionID, o, reason)
		return ""
	}
	// We hold the run-guard for this session, so any hot-reload that happened
	// between turns can now be applied: migrate the pin to the current generation
	// before the dispatch loop resolves squads.
	d.Manager.MigrateToCurrent(sessionID)
	if d.Manager.LookupSquad(sessionID, meta.Squad) == nil {
		pm.abortInjected(sessionID, o, fmt.Sprintf("squad %q no longer exists", meta.Squad))
		return "" // no runnable squad (e.g. session dropped mid-flight)
	}
	// First injected turn after a restart: rebuild the model's context from
	// the transcript (mailbox, schedules, spawn and durable-question resumes).
	if meta.Turns > 0 {
		reseedIfCold(ctx, d.Manager, userID, sessionID, meta.Squad)
	}

	ctx = injectedTurnContext(turnContext(ctx, d, sessionID, userID), o, meta.Hidden)

	// Arm the per-turn spend ceiling for this injected turn too. A spawned task or
	// a scheduled routine runs unattended, so an unbounded one is worse here than
	// in the interactive path: nobody is watching it burn. The gate's ask lands on
	// this session, where the user sees it whenever they open it.
	d.startTurnBudget(sessionID)

	routerSquad := d.Manager.RouterSquad()

	// Per-agent token usage accumulated across every answering hop, persisted on
	// the turn (below) so the session's context ring + cost survive a reload —
	// same data the interactive path records. priceFor freezes the agent's prices
	// onto the usage so a later price change never rewrites this turn's budget.
	// Attributed to the answering ROOT agent from the per-session ADK stream (not
	// the shared, session-unfiltered event bus), so a concurrent turn on another
	// session can never contaminate it; sub-agent tokens are consequently not
	// separately captured for background turns.
	usageAccum := map[string]sessions.TokenUsage{}
	priceFor := agentPriceMap(d.Manager.Lookup(sessionID))
	turnStart := time.Now()

	// repliedToSender records whether the answering squad sent any mailbox message
	// during the turn (teammate_tell/teammate_ask, the squad root's always-on
	// reply channel). When it did, the host backstop below stands down so the
	// sender never gets a duplicate reply.
	repliedToSender := false

	// Memory writes made during the turn, persisted with it so the web UI shows
	// their chip after a reload (injected turns emit no SSE tool frames).
	var memCalls injectedMemoryRecorder

	// run executes one squad hop and returns its final assistant text. On the
	// router hop we suppress the router's chatter when it actually routed
	// (PendingRoute) — mirroring the interactive runHop — so only the answering
	// squad's reply is persisted; a router hop that instead talks to the "user"
	// (no route) is kept as the reply.
	run := func(rctx context.Context, sq *toolkitagent.SquadInstance, squadName string, hopParts []*genai.Part) (string, error) {
		rootAgent := "leader"
		if sq.Leader != nil {
			rootAgent = sq.Leader.Name()
		}
		// The router hop's own tiny LLM call is not attributed to a user-facing
		// squad (and its text is dropped), so skip usage accounting for it.
		countUsage := !(routerSquad != "" && squadName == routerSquad)
		seq := sq.Runner.Run(rctx, userID, sessionID,
			&genai.Content{Role: "user", Parts: hopParts}, adkagent.RunConfig{})
		var buf strings.Builder
		seq(func(ev *session.Event, err error) bool {
			if err != nil {
				return false
			}
			if ev == nil {
				return true
			}
			// Usage may arrive on a content-less final event, so account for it
			// before the ev.Content nil-check below. Session-scoped (this runner's
			// stream), so no cross-session contamination.
			if countUsage {
				if u := ev.LLMResponse.UsageMetadata; u != nil {
					cacheRead, cacheCreate := llm.CacheCounts(u)
					pm.recordInjectedUsage(sessionID, rootAgent, int64(u.PromptTokenCount),
						int64(u.CandidatesTokenCount), cacheRead, cacheCreate, usageAccum, priceFor, sq.LeaderCfg)
				}
			}
			if ev.Content == nil {
				return true
			}
			if ev.LLMResponse.Partial { // skip partial streaming tokens
				return true
			}
			for _, p := range ev.Content.Parts {
				if p == nil {
					continue
				}
				if p.FunctionResponse != nil {
					recordSkillLoad(sessionID, rootAgent, p.FunctionResponse.Name, p.FunctionResponse.Response)
					memCalls.result(p.FunctionResponse)
					injectedShellWrites(sessionID, p.FunctionResponse)
				}
				// A mailbox send by the answering squad disarms the backstop.
				if p.FunctionCall != nil {
					memCalls.call(p.FunctionCall, utf16Len(buf.String()))
					if o.ReplyTo != "" && (p.FunctionCall.Name == "teammate_tell" || p.FunctionCall.Name == "teammate_ask") {
						repliedToSender = true
					}
					continue
				}
				if p.Text != "" && p.FunctionResponse == nil {
					buf.WriteString(p.Text)
				}
			}
			return true
		})
		if routerSquad != "" && squadName == routerSquad && d.Manager.PendingRoute(sessionID) {
			return "", nil // routed → drop the router's chatter
		}
		return buf.String(), nil
	}

	// notify fires when control moves to another squad: persist the new squad on
	// the session (so follow-up messages from the sender continue in it and it
	// survives a restart) and tell open browsers to update the squad label.
	notify := func(from, to, reason string) {
		d.Registry.SetSquad(sessionID, to)
		_ = sessions.SetConversationSquad(sessionID, to)
		pm.bcast.broadcast("routing", sessionID)
	}

	initialParts := []*genai.Part{{Text: o.AnswerPrompt}}
	routerParts := []*genai.Part{{Text: o.RouterPrompt}}
	_, reply, err := d.Manager.RunWithRouting(
		ctx, userID, sessionID, meta.Squad, initialParts, routerParts, run, notify)
	if err != nil {
		log.Printf("mailbox push: routing run error for %s: %v", sessionID, err)
	}

	reply = strings.TrimSpace(reply)
	if reply != "" {
		// Persist the clean message (PersistPrompt, default routerPrompt), not the
		// answer-only reply directive, so the transcript reads as the received message.
		if perr := sessions.AppendConversationTurnRecord(sessionID, o.PersistPrompt, reply, usageAccum, time.Since(turnStart).Milliseconds(), memCalls.calls); perr != nil {
			log.Printf("mailbox push: persist failed for %s: %v", sessionID, perr)
		}
		d.Registry.Touch(sessionID)
	}

	// Host-side reply backstop: a mailbox-originated turn MUST send its result
	// back to the waiting sender. If the answering squad already did so
	// (repliedToSender) we stand down to avoid a duplicate; otherwise the host
	// forwards the reply once so the sender's workflow is never stranded.
	if o.ReplyTo != "" && !repliedToSender && reply != "" {
		pm.sendMailboxBackstop(d, userID, sessionID, o.ReplyTo, reply)
	}

	// Signal any open /events SSE connections so the UI can refresh.
	if o.SSEEvent == "mailbox_push" {
		pm.bcast.notify(sessionID)
	} else {
		pm.bcast.broadcast(o.SSEEvent, sessionID)
	}
	return reply
}

// sendMailboxBackstop forwards a routed turn's reply back to the originating
// sender when the answering squad did not itself reply. It addresses the sender
// exactly like a normal squad reply would: `replyTo` (the sender's friendly
// session name) is resolved to its canonical mailbox address via the registry,
// and the From is this session's canonical address (NameFunc(...,"leader") — the
// address it is registered/watched under), so the sender can reverse-resolve it
// to this session's friendly name and reply back. A single Send to a single
// inbound message, so it cannot ping-pong. Uses context.Background() (like the
// teammate tools) so delivery is decoupled from the turn's context.
func (pm *pushManager) sendMailboxBackstop(d serverDeps, userID, sessionID, replyTo, body string) {
	if d.Manager == nil {
		return
	}
	infra := d.Manager.Infra()
	if infra == nil || infra.Backend == nil {
		return
	}
	toAddr := replyTo
	if infra.Registry != nil {
		if addr, ok := infra.Registry.Lookup(replyTo); ok {
			toAddr = addr
		}
	}
	fromAddr := infra.NameFunc(userID, sessionID, "leader")
	if err := infra.Backend.Send(context.Background(), toAddr, teammates.Message{From: fromAddr, Body: body}); err != nil {
		log.Printf("mailbox backstop: reply to %q failed for %s: %v", replyTo, sessionID, err)
	}
}
