package agent

import (
	"testing"

	"github.com/blouargant/omnis/internal/askuser"
)

// The ask_user_cancel bus payload says whether the question was answered, as a
// boolean only: the answer's text (a typed secret, an OAuth code) never rides
// the event bus.
func TestAskCancelPayloadCarriesAnsweredOnly(t *testing.T) {
	q := askuser.Question{ID: "q1", SessionID: "s1"}
	p := askCancelPayload(q, askuser.Answer{Text: "secret"})
	if p["answered"] != true || p["question_id"] != "q1" || p["session_id"] != "s1" {
		t.Fatalf("answered payload: %v", p)
	}
	for _, v := range p {
		if v == "secret" {
			t.Fatalf("answer text leaked into the payload: %v", p)
		}
	}
	if p := askCancelPayload(q, askuser.Answer{Cancelled: true}); p["answered"] != false {
		t.Fatalf("cancelled payload: %v", p)
	}
}
