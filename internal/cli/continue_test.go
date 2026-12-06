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
		"The plan is ready. Shall I proceed with the migration?":                                                                                                             true,
		// an optional offer at the end of a finished answer is not a stop
		"Done: the report is in /app/out.csv and all checks pass. Want me to also add a chart?": false,
		"All files written. Let me know if you have questions.":                                 false,
	}
	for text, want := range cases {
		if got := prematureStop(text) != ""; got != want {
			t.Errorf("prematureStop(%.60q) = %v, want %v", text, got, want)
		}
	}
	if !strings.Contains(continuationPrompt("x"), "decide it yourself") {
		t.Fatal("the continuation must tell the model nobody will answer")
	}
	if !strings.Contains(continuationPrompt("x"), "Do not summarise") {
		t.Fatal("the continuation must tell the model not to summarise again")
	}
}
