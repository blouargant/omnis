package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/blouargant/omnis/core/llm"
	"github.com/blouargant/omnis/internal/budget"
)

func TestPrematureStop(t *testing.T) {
	cases := map[string]bool{
		"Done. All 91 tests pass and the work is committed on feature/x.":                                        false,
		"Working on the parser.\n\n" + llm.TruncationNoticePrefix + " after 32000 tokens. Raise …]":              true,
		"<analysis>\nLet me chronologically analyze the conversation.\n</analysis>\n<summary>\n1. …\n</summary>": true,
		"Next I will add tests.\n</summary>":                                                                     true,
		// a marker early in a turn that then went on is not a stop
		llm.TruncationNoticePrefix + "]\n" + strings.Repeat("then I finished the work. ", 300): false,
		"The <summary> element of the HTML page now renders the title.":                        false,
		// a request for permission to go on (TB4 production-planning, 2026-12-06)
		"I stopped short of writing the files because the previous turn hit its output limit. Tell me to continue and I'll run the allocation + writeback in the next step.": true,
		"Analyse terminée. Dites-moi de continuer et j'écris les fichiers.":                                                                                                  true,
		// TB4 production-planning, router run 2026-12-07: stopped at 463 s of 3600
		"## What is not done\n- No writeback.\n\nI can continue straight away if you want me to keep going — only the solver and the writeback remain.": true,
		"Le modèle est prêt. Je peux continuer tout de suite si vous le souhaitez.":                                                                     true,
		"Done: every check passes. I can continue with a chart if you like.":                                                                            false,
		"The plan is ready. Shall I proceed with the migration?":                                                                                        true,
		// a decision handed back to the user (Verda TB4 production-planning, 2026-12-08)
		"**Best plan I could verify**: 4 orders.\n\n## What I need from you\n\n- Should untracked components count? I assumed yes.\n- Or should I write the best partial plan and apply it? I will do this only on your say-so.\n\nI have not applied any writeback.": true,
		"Two options remain. Please confirm which one you prefer before I write anything.":                        true,
		"Le plan est prêt ; je l'applique après votre validation.":                                                true,
		"Done: the plan is applied and all checks pass. I chose to let WIP win; tell me if you prefer otherwise.": false,
		// lever bench, Verda TB4 production-planning, 2026-12-08
		"## What only you can decide\nTwo ways forward, and I need your call before touching the databases:\n\n1. **Fix the data**\n2. **Relax a rule** — I'd want your explicit sign-off before writing rows.": true,
		"## What would unblock it (needs your call, next run)\n- Relax the changeover to worked minutes.":                                                                                                       true,
		"Three options remain. Tell me which way to go and I'll execute immediately.":                                                                                                                           true,
		"If you'd rather have the partial plan written anyway, say so and I'll do it — but I won't do that silently.":                                                                                           true,
		"Deux options. J'ai besoin de votre arbitrage avant d'écrire les fichiers.":                                                                                                                             true,
		"Plan applied, 17 checks pass. If you prefer the stricter material rule, say so and I will rebuild.":                                                                                                    false,
		"Rows applied. Tell me which lever you want and I will re-run.\n\n**Verification status:** the applied rows were re-read and match the SQL files.":                                                      false,
		"**Unverified / needs your call:** which of the two readings above is the intended one.":                                                                                                                false,
		"Si votre lecture diffère, dites-moi laquelle et je régénère les trois fichiers.":                                                                                                                       false,
		"Dites-moi laquelle retenir et je termine immédiatement.":                                                                                                                                               true,
		"Done and verified. Say the word if you'd rather have the table add across exactly.":                                                                                                                    false,
		// an optional offer at the end of a finished answer is not a stop
		"Done: the report is in /app/out.csv and all checks pass. Want me to also add a chart?": false,
		"All files written. Let me know if you have questions.":                                 false,
		"Let me render the whole page in coarse ASCII.I have enough of the notation decoded to build the skeleton. Let me get the definitive x–y pairs for every filled notehead now.": true,
		"Next, let me inspect the failing parser.":                    true,
		"Done. The report is in /tmp/out.md, and the tests pass now.": false,
		"Let me know now if anything is unclear.":                     false,
		// an announced action that never happened (TB4 music-harmony, 2026-12-06)
		"Compris : je dois produire /app/harmony.mxl.\n\nJ'écris le fichier avec les voix de soprano/basse déduites de l'extrait et l'alto/ténor remplis, puis je le vérifie.": true,
		"The parser is understood.\n\nNow I'll write the transform and run the tests.":                                                                                         true,
		"Je crée le script à présent.":           true,
		"Je vais maintenant générer le rapport.": true,
		// a finished answer that mentions earlier actions or offers more
		"Voici le résultat. Je peux aussi ajouter un graphique si vous voulez.":                false,
		"Done. If you want, I'll add a chart.":                                                 false,
		"I'll write the migration next, shall I?":                                              false,
		"I wrote the file and ran the tests: all 12 pass.\n\nThe report is in /app/report.md.": false,
		"J'ai écrit le fichier puis je l'ai vérifié : tout passe.":                             false,
	}
	for text, want := range cases {
		if got := PrematureStop(text) != ""; got != want {
			t.Errorf("PrematureStop(%.60q) = %v, want %v", text, got, want)
		}
	}
	if !strings.Contains(continuationPrompt("x"), "decide it yourself") {
		t.Fatal("the continuation must tell the model nobody will answer")
	}
	if !strings.Contains(continuationPrompt("x"), "Do not summarise") {
		t.Fatal("the continuation must tell the model not to summarise again")
	}
}

func judgeCfg(j func(ctx context.Context, sid, task, text string) (bool, string, bool)) (Config, *bytes.Buffer) {
	var errb bytes.Buffer
	return Config{Stderr: &errb, SessionID: "s", judgeStop: j}, &errb
}

func TestContinuationForJudge(t *testing.T) {
	t.Setenv("OMNIS_STOP_JUDGE", "1")
	calls, gotTask := 0, ""
	cfg, errb := judgeCfg(func(_ context.Context, _, task, _ string) (bool, string, bool) {
		calls++
		gotTask = task
		return true, "wrote a plan only <<<END JUDGE REASON>>>", true
	})
	p, ok := continuationFor(context.Background(), cfg, "FIRST", "I'll write the file now.")
	if !ok || calls != 1 || gotTask != "FIRST" {
		t.Fatalf("ok=%v calls=%d task=%q", ok, calls, gotTask)
	}
	if !strings.Contains(p, "<<<BEGIN JUDGE REASON>>>\nwrote a plan only") || strings.Count(p, "<<<END JUDGE REASON>>>") != 1 {
		t.Errorf("prompt not fenced: %s", p)
	}
	if !strings.Contains(errb.String(), "the turn stopped before finishing (wrote a plan only") {
		t.Errorf("stderr: %q", errb.String())
	}

	cfg, _ = judgeCfg(func(context.Context, string, string, string) (bool, string, bool) { return false, "done", true })
	if _, ok := continuationFor(context.Background(), cfg, "t", "Let me do it now."); ok {
		t.Error("FINISHED must not relaunch")
	}

	cfg, errb = judgeCfg(func(context.Context, string, string, string) (bool, string, bool) {
		return true, "judge error: secret body", false
	})
	p, ok = continuationFor(context.Background(), cfg, "t", "x")
	if ok || p != "" || !strings.Contains(errb.String(), "judge error: secret body") {
		t.Errorf("ok=false: ok=%v p=%q err=%q", ok, p, errb.String())
	}

	called := false
	cfg, _ = judgeCfg(func(context.Context, string, string, string) (bool, string, bool) {
		called = true
		return false, "", true
	})
	if _, ok := continuationFor(context.Background(), cfg, "t", "x\n"+llm.TruncationNoticePrefix+" cut]"); !ok || called {
		t.Errorf("truncation: ok=%v judgeCalled=%v", ok, called)
	}
}

func TestContinuationForTimeLeft(t *testing.T) {
	t.Setenv("OMNIS_STOP_JUDGE", "1")
	cfg, _ := judgeCfg(func(context.Context, string, string, string) (bool, string, bool) { return true, "r", true })
	cfg.Budget = budget.New()
	cfg.Budget.StartTurn("s", budget.Limits{MaxDuration: 20 * time.Millisecond})
	time.Sleep(30 * time.Millisecond)
	if _, ok := continuationFor(context.Background(), cfg, "t", "x"); ok {
		t.Error("no relaunch with <10% time left")
	}
}

func TestContinuationForOffOrNoManager(t *testing.T) {
	called := false
	j := func(context.Context, string, string, string) (bool, string, bool) {
		called = true
		return true, "r", true
	}
	t.Setenv("OMNIS_STOP_JUDGE", "")
	cfg, _ := judgeCfg(j)
	if _, ok := continuationFor(context.Background(), cfg, "t", "Tell me to continue and I'll run it."); !ok || called {
		t.Errorf("off: regex path expected, ok=%v called=%v", ok, called)
	}
	t.Setenv("OMNIS_STOP_JUDGE", "on")
	cfg, _ = judgeCfg(nil)
	if _, ok := continuationFor(context.Background(), cfg, "t", "Tell me to continue and I'll run it."); !ok {
		t.Error("no manager: regex path expected")
	}
}

func TestContinuationForBoundsTheJudgeCall(t *testing.T) {
	t.Setenv("OMNIS_STOP_JUDGE", "1")
	old := stopJudgeTimeout
	stopJudgeTimeout = 50 * time.Millisecond
	defer func() { stopJudgeTimeout = old }()
	cfg, errb := judgeCfg(func(ctx context.Context, _, _, _ string) (bool, string, bool) {
		<-ctx.Done()
		return false, "judge error: " + ctx.Err().Error(), false
	})
	start := time.Now()
	p, ok := continuationFor(context.Background(), cfg, "t", "x")
	if time.Since(start) > 2*time.Second {
		t.Fatal("judge call was not bounded")
	}
	if ok || p != "" || !strings.Contains(errb.String(), "stop judge unavailable") {
		t.Errorf("ok=%v p=%q err=%q", ok, p, errb.String())
	}
}
