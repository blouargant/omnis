package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/v2/agent"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/askuser"
)

var delArgs = map[string]any{"args": []any{"workspaces", "delete", "-n", "ws-min-cpu"}}

func consentQuestion() askUserIn {
	return askUserIn{
		Kind:          "single",
		Prompt:        "Supprimer ws-min-cpu ?",
		Choices:       []string{"Oui, supprimer", "Non, annuler"},
		Authorizes:    &authorizedCall{Tool: "destructive", Arguments: delArgs},
		ApproveChoice: "Oui, supprimer",
	}
}

// answerWith resolves the next question of sid with ans and returns the
// question that was asked.
func answerWith(t *testing.T, reg *askuser.Registry, sid string, ans func(askuser.Question) askuser.Answer) chan askuser.Question {
	t.Helper()
	got := make(chan askuser.Question, 1)
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if qs := reg.Pending(sid); len(qs) == 1 {
				got <- qs[0]
				_ = reg.Resolve(sid, qs[0].ID, ans(qs[0]))
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		close(got)
	}()
	return got
}

func ctxFor(sid string) *fakeToolCtx {
	return &fakeToolCtx{StrictContextMock: agent.StrictContextMock{Ctx: context.Background()}, sid: sid}
}

func TestAskGrantsConsentOnApproveChoice(t *testing.T) {
	reg := askuser.NewRegistry()
	c := permissions.NewConsents()
	h := askUserHandler(reg, WithConsents(c, func(adk.ToolContext) string { return "real" }))
	answerWith(t, reg, "s1", func(askuser.Question) askuser.Answer {
		return askuser.Answer{Selected: []string{"Oui, supprimer"}}
	})
	if _, err := h(ctxFor("s1"), consentQuestion()); err != nil {
		t.Fatal(err)
	}
	if !c.Take("real", []string{"destructive"}, delArgs) {
		t.Fatal("yes must grant a consent keyed on the session func's id")
	}
}

func TestAskNoConsentOnOtherChoice(t *testing.T) {
	reg := askuser.NewRegistry()
	c := permissions.NewConsents()
	h := askUserHandler(reg, WithConsents(c, nil))
	answerWith(t, reg, "s1", func(askuser.Question) askuser.Answer {
		return askuser.Answer{Selected: []string{"Non, annuler"}}
	})
	if _, err := h(ctxFor("s1"), consentQuestion()); err != nil {
		t.Fatal(err)
	}
	if c.Take("s1", []string{"destructive"}, delArgs) {
		t.Fatal("no must not grant")
	}
}

func TestAskNoConsentOnCancel(t *testing.T) {
	reg := askuser.NewRegistry()
	c := permissions.NewConsents()
	h := askUserHandler(reg, WithConsents(c, nil))
	answerWith(t, reg, "s1", func(askuser.Question) askuser.Answer {
		return askuser.Answer{Selected: []string{"Oui, supprimer"}, Cancelled: true}
	})
	_, _ = h(ctxFor("s1"), consentQuestion())
	if c.Take("s1", []string{"destructive"}, delArgs) {
		t.Fatal("a cancelled question must not grant")
	}
}

func TestAskConsentValidation(t *testing.T) {
	cases := map[string]func(*askUserIn){
		"approve_choice":                 func(in *askUserIn) { in.ApproveChoice = "" },
		"authorizes":                     func(in *askUserIn) { in.Authorizes = nil },
		"not one of":                     func(in *askUserIn) { in.ApproveChoice = "Peut-être" },
		"authorizes.tool":                func(in *askUserIn) { in.Authorizes = &authorizedCall{Arguments: delArgs} },
		"kind \"single\" or \"confirm\"": func(in *askUserIn) { in.Kind = "multi" },
	}
	for want, mut := range cases {
		in := consentQuestion()
		mut(&in)
		err := validateAskUserIn(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
}

func TestAskConsentNotShown(t *testing.T) {
	reg := askuser.NewRegistry()
	h := askUserHandler(reg, WithConsents(permissions.NewConsents(), nil))
	got := answerWith(t, reg, "s1", func(askuser.Question) askuser.Answer {
		return askuser.Answer{Selected: []string{"Non, annuler"}}
	})
	in := consentQuestion()
	if _, err := h(ctxFor("s1"), in); err != nil {
		t.Fatal(err)
	}
	q := <-got
	if q.Prompt != in.Prompt || strings.Join(q.Choices, "|") != strings.Join(in.Choices, "|") ||
		strings.Contains(q.Prompt, "workspaces") {
		t.Fatalf("question shown must be the agent's alone, got %+v", q)
	}
}

func TestAskWithoutOptionIgnoresFields(t *testing.T) {
	reg := askuser.NewRegistry()
	h := askUserHandler(reg)
	answerWith(t, reg, "s1", func(askuser.Question) askuser.Answer {
		return askuser.Answer{Selected: []string{"Oui, supprimer"}}
	})
	if _, err := h(ctxFor("s1"), consentQuestion()); err != nil {
		t.Fatal(err)
	}
}

// I1: a later "no" (or cancel) to a question naming the same call cancels
// the earlier yes.
func TestAskRevokesConsentOnLaterNo(t *testing.T) {
	reg := askuser.NewRegistry()
	c := permissions.NewConsents()
	h := askUserHandler(reg, WithConsents(c, nil))
	answerWith(t, reg, "s1", func(askuser.Question) askuser.Answer {
		return askuser.Answer{Selected: []string{"Oui, supprimer"}}
	})
	if _, err := h(ctxFor("s1"), consentQuestion()); err != nil {
		t.Fatal(err)
	}
	answerWith(t, reg, "s1", func(askuser.Question) askuser.Answer {
		return askuser.Answer{Selected: []string{"Non, annuler"}}
	})
	if _, err := h(ctxFor("s1"), consentQuestion()); err != nil {
		t.Fatal(err)
	}
	if c.Take("s1", []string{"destructive"}, delArgs) {
		t.Fatal("a later no must revoke the consent")
	}
}
