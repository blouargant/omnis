package cli

import (
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/llm"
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
