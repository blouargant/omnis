// judge_stop_cmd.go — hidden `omnis judge-stop` subcommand (not in help). Runs
// today's regex stop detector and the model stop judge on one recorded run
// (task file + final-text file) and prints one JSON line, so omnis-benches can
// replay recorded runs offline.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/internal/cli"
)

// judgeStopFunc is the seam over the model judge; it also returns the
// judge's prompt and output token counts.
type judgeStopFunc func(ctx context.Context, task, text string) (stopped bool, reason string, ok bool, promptTok, outTok int64)

const judgeStopTail = 4000

// tailUTF8 keeps the last n bytes of s, cut on a rune boundary.
func tailUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

func judgeStop(ctx context.Context, args []string, judge judgeStopFunc, out io.Writer) error {
	fs := flag.NewFlagSet("judge-stop", flag.ContinueOnError)
	taskPath := fs.String("task", "", "file holding the task prompt")
	textPath := fs.String("text", "", "file holding the agent's final text")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *taskPath == "" || *textPath == "" {
		return fmt.Errorf("usage: omnis judge-stop --task FILE --text FILE")
	}
	task, err := os.ReadFile(*taskPath)
	if err != nil {
		return fmt.Errorf("read --task: %w", err)
	}
	text, err := os.ReadFile(*textPath)
	if err != nil {
		return fmt.Errorf("read --text: %w", err)
	}
	tail := tailUTF8(string(text), judgeStopTail)
	stopped, reason, ok, pt, ot := judge(ctx, strings.TrimSpace(string(task)), tail)
	rec := map[string]any{
		"regex":         cli.PrematureStop(tail),
		"stopped":       stopped,
		"reason":        reason,
		"ok":            ok,
		"prompt_tokens": pt,
		"output_tokens": ot,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(b))
	return err
}

func runJudgeStop(ctx context.Context, opts options, args []string) error {
	agentOpts := agent.Options{
		AppName:          opts.appName,
		ConfigPath:       opts.configPath,
		ConfigPathStrict: opts.configPath != "",
		DebugLogging:     opts.debug,
	}
	infra, err := agent.BuildInfrastructure(ctx, agentOpts)
	if err != nil {
		return err
	}
	defer infra.Close()
	if agentOpts.Repo == "" {
		agentOpts.Repo = infra.Repo
	}
	if agentOpts.AppName == "" {
		agentOpts.AppName = infra.AppName
	}
	inst, err := agent.BuildInstance(ctx, infra, agentOpts, 1)
	if err != nil {
		return err
	}
	manager := agent.NewManager(infra, inst)
	defer manager.Close()

	var pt, ot atomic.Int64
	sub := infra.Bus.Subscribe(events.EventAfterModel, func(_ string, p map[string]any) {
		if a, _ := p["agent"].(string); a != agent.StopJudgeAgent {
			return
		}
		if u, ok := p["usage"].(map[string]any); ok {
			if v, ok := u["prompt_tokens"].(int64); ok {
				pt.Add(v)
			}
			if v, ok := u["candidates_tokens"].(int64); ok {
				ot.Add(v)
			}
		}
	})
	defer sub.Off()

	judge := func(ctx context.Context, task, text string) (bool, string, bool, int64, int64) {
		s, r, ok := manager.JudgeStop(ctx, "judge-stop", task, text)
		return s, r, ok, pt.Load(), ot.Load()
	}
	return judgeStop(ctx, args, judge, os.Stdout)
}
