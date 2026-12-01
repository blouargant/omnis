package askuser_test

import (
	"testing"

	"github.com/blouargant/omnis/internal/askuser"
)

func TestOAuthKindPayloadCarriesLink(t *testing.T) {
	p := askuser.QuestionToPayload(askuser.Question{
		ID: "q", Kind: askuser.KindOAuth, Prompt: "Sign in to github",
		Link: "/api/mcp/oauth/start?id=abc",
	})
	if p["kind"] != "oauth" {
		t.Fatalf("kind = %v, want oauth", p["kind"])
	}
	if p["link"] != "/api/mcp/oauth/start?id=abc" {
		t.Fatalf("link = %v", p["link"])
	}
	if _, ok := askuser.QuestionToPayload(askuser.Question{ID: "y"})["link"]; ok {
		t.Fatal("link must be omitted when empty")
	}
}
