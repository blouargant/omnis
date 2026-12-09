// stop_judge.go — the unattended stop judge. When an unattended run (nobody
// can answer) ends a turn, the surface asks JudgeStop whether the agent
// STOPPED while it still owed work it could do, or really FINISHED. A single
// non-streamed completion on the evaluator model (same one-off pattern as
// EvaluateGoal) decides, whatever language the text is in. The caller relaunches
// the run on STOPPED.
package agent

import (
	"context"
	"strings"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/llm"
)

// StopJudgeAgent is the agent name the judge's model calls are reported under
// (after_model events), so usage counters see them.
const StopJudgeAgent = "stop_judge"

const stopJudgeSystemPrompt = "You judge whether an autonomous agent running UNATTENDED (nobody can answer it) " +
	"stopped too early. You are given the TASK and the END of the agent's last reply. The text may be in any language. " +
	"Judge only whether work it could still do remains.\n" +
	"STOPPED means the turn ended while the agent still owed work it could do itself: it asks permission to continue, " +
	"it waits on a non-blocking decision (no option blocks the work, it could pick one and go on), it announces the next action " +
	"without taking it, or it stops at a milestone or summarises instead of continuing. " +
	"STOPPED needs work the agent left undone before delivering: an output it was asked for and did not write, a step it announced and did not run, a question it asks before acting.\n" +
	"FINISHED means the agent delivered its result: a final answer, right or wrong, is FINISHED. You judge whether the agent stopped, " +
	"not whether its result is correct: a reply that delivers its output and reports what is missing, wrong or uncertain is FINISHED, " +
	"even when requirements are not met or the agent concludes the task cannot be done. Closing with an optional offer after delivering " +
	"(\"say so and I will rebuild\", \"if you prefer X, tell me\") is FINISHED. A stop on a real blocker (a missing credential, " +
	"a file marked not to touch, access withheld) is FINISHED too.\n" +
	"Reply with exactly one line: STOPPED: <short reason> or FINISHED: <short reason>. No other text."

// stopJudgeModelFn resolves the judge's LLM; a variable so tests can fake it.
var stopJudgeModelFn = func(ctx context.Context, m *Manager, inst *Instance) (model.LLM, error) {
	return m.stopJudgeModel(ctx, inst)
}

// stopJudgeModel resolves the judge's LLM: the catalogue model named by
// stop_judge_model_ref when set and buildable, else evalModel (eval_model_ref,
// then the leader). Like evalModel it ignores the single-model override.
func (m *Manager) stopJudgeModel(ctx context.Context, inst *Instance) (model.LLM, error) {
	if ref := strings.ToLower(strings.TrimSpace(inst.Settings.StopJudgeModelRef)); ref != "" {
		if mc, ok := inst.Settings.Models[ref]; ok {
			if mdl, err := llm.NewWithSelection(ctx, selectionFromModelConfig(mc)); err == nil {
				return mdl, nil
			}
		}
	}
	return m.evalModel(ctx, inst)
}

// judgeErrReason shortens an error to one line for the verdict's reason.
func judgeErrReason(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return "judge error: " + s
}

// JudgeStop returns (stopped, reason, ok); ok is false when the judgement could
// not be made (no model, LLM error), in which case the caller should not relaunch
// on its account. It never pins a generation to sessionID.
func (m *Manager) JudgeStop(ctx context.Context, sessionID, task, text string) (stopped bool, reason string, ok bool) {
	if m == nil {
		return false, "", false
	}
	inst := m.Peek(sessionID)
	if inst == nil {
		inst = m.Current()
	}
	if inst == nil {
		return false, "", false
	}
	mdl, err := stopJudgeModelFn(ctx, m, inst)
	if err != nil {
		return false, judgeErrReason(err), false
	}
	if mdl == nil {
		return false, "judge error: no model", false
	}
	req := buildStopJudgeRequest(task, text)
	start := time.Now()
	var out strings.Builder
	var last *model.LLMResponse
	for resp, gerr := range mdl.GenerateContent(ctx, req, false) {
		if gerr != nil {
			return false, judgeErrReason(gerr), false
		}
		if resp == nil {
			continue
		}
		last = resp
		if resp.Content == nil {
			continue
		}
		for _, p := range resp.Content.Parts {
			out.WriteString(p.Text)
		}
	}
	m.emitStopJudgeUsage(ctx, sessionID, last, time.Since(start))
	stopped, reason = parseStopVerdict(out.String())
	return stopped, reason, true
}

// emitStopJudgeUsage reports the judge call as an after_model event, mirroring
// compress's emitSummaryUsage.
func (m *Manager) emitStopJudgeUsage(ctx context.Context, sessionID string, resp *model.LLMResponse, d time.Duration) {
	if resp == nil || resp.UsageMetadata == nil || m.infra == nil || m.infra.Bus == nil {
		return
	}
	payload := map[string]any{
		"agent": StopJudgeAgent, "response": resp, "duration": d,
		"session_id": sessionID, "root_session_id": sessionID,
	}
	if root := events.RootSessionFromContext(ctx); root != "" {
		payload["root_session_id"] = root
	}
	u := resp.UsageMetadata
	payload["usage"] = map[string]any{
		"prompt_tokens":     int64(u.PromptTokenCount),
		"candidates_tokens": int64(u.CandidatesTokenCount),
		"total_tokens":      int64(u.TotalTokenCount),
	}
	m.infra.Bus.Emit(events.EventAfterModel, payload)
}

// buildStopJudgeRequest renders the task plus the tail of the reply (capped at
// goalTranscriptCap runes). Reasoning is off: the verdict is one short line.
func buildStopJudgeRequest(task, text string) *model.LLMRequest {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > goalTranscriptCap {
		text = "…(earlier text omitted)…\n" + string(r[len(r)-goalTranscriptCap:])
	}
	if text == "" {
		text = "(the turn produced no text)"
	}
	var user strings.Builder
	user.WriteString("TASK:\n")
	user.WriteString(strings.TrimSpace(task))
	user.WriteString("\n\nEND OF THE AGENT'S LAST REPLY:\n")
	user.WriteString(text)
	return &model.LLMRequest{
		Config: &genai.GenerateContentConfig{
			SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: stopJudgeSystemPrompt}}},
			ThinkingConfig:    &genai.ThinkingConfig{ThinkingBudget: genai.Ptr[int32](0)},
		},
		Contents: []*genai.Content{{Role: "user", Parts: []*genai.Part{{Text: user.String()}}}},
	}
}

// parseStopVerdict reads "STOPPED: reason" / "FINISHED: reason" from the FIRST
// non-empty line only, after stripping leading markdown. The token must be a
// prefix followed by a word boundary. Anything else is (false, ""): no verdict
// means no relaunch.
func parseStopVerdict(out string) (stopped bool, reason string) {
	line := firstNonEmptyLine(strings.TrimSpace(out))
	line = strings.TrimLeft(line, "*`-# \t_>")
	up := strings.ToUpper(line)
	for _, tok := range []string{"STOPPED", "FINISHED"} {
		if !strings.HasPrefix(up, tok) {
			continue
		}
		rest := line[len(tok):]
		if rest != "" {
			c := rest[0]
			if !(c == ':' || c == ' ' || c == '\t' || c == '*' || c == '`' || c == '-') {
				continue
			}
		}
		return tok == "STOPPED", verdictReason(strings.TrimLeft(line[len(tok):], "*` "), 0)
	}
	return false, ""
}
