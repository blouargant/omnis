package agent

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// IconInput is what the icon suggester reads: a collection's name, instructions
// and recent conversation titles, or a free search query (Query set).
type IconInput struct {
	Name         string
	Instructions string
	Titles       []string
	Query        string
}

const (
	iconInstructionsCap = 2000
	iconTitlesCap       = 20
	iconKeywordsCap     = 12
	iconTimeout         = 20 * time.Second
)

const iconSystemPrompt = `You help pick an icon from the Lucide icon set.
You are given either a chat collection (its name, instructions and recent conversation titles) or a search typed by a user, possibly in a language other than English.
Answer with up to 12 short English keywords describing the subject, most fitting first, one per line.
A keyword may be a Lucide icon name when you know one that fits. Write nothing else.`

// SuggestIconKeywords asks the evaluator model (eval_model_ref, else the
// current generation's leader model) for English keywords describing a
// collection or a search; the caller ranks the icon catalogue with them.
func (m *Manager) SuggestIconKeywords(ctx context.Context, in IconInput) ([]string, error) {
	if m == nil {
		return nil, errors.New("no agent manager")
	}
	inst := m.Current()
	if inst == nil {
		return nil, errors.New("no agent generation")
	}
	mdl, err := m.evalModel(ctx, inst)
	if err != nil {
		return nil, err
	}
	return suggestIconKeywordsWith(ctx, mdl, in)
}

func suggestIconKeywordsWith(ctx context.Context, mdl model.LLM, in IconInput) ([]string, error) {
	if mdl == nil {
		return nil, errors.New("no model")
	}
	ctx, cancel := context.WithTimeout(ctx, iconTimeout)
	defer cancel()
	var out strings.Builder
	for resp, err := range mdl.GenerateContent(ctx, buildIconRequest(in), false) {
		if err != nil {
			return nil, err
		}
		if resp == nil || resp.Content == nil {
			continue
		}
		for _, p := range resp.Content.Parts {
			out.WriteString(p.Text)
		}
	}
	return parseIconKeywords(out.String()), nil
}

// buildIconRequest renders the request. Reasoning is off: the answer is a short
// list, and reasoning models overrun the timeout (see buildGoalEvalRequest).
func buildIconRequest(in IconInput) *model.LLMRequest {
	var user strings.Builder
	if q := strings.TrimSpace(in.Query); q != "" {
		user.WriteString("Search: ")
		user.WriteString(q)
	} else {
		user.WriteString("Collection: ")
		user.WriteString(strings.TrimSpace(in.Name))
		if ins := strings.TrimSpace(in.Instructions); ins != "" {
			if r := []rune(ins); len(r) > iconInstructionsCap {
				ins = string(r[:iconInstructionsCap])
			}
			user.WriteString("\nInstructions: ")
			user.WriteString(ins)
		}
		titles := in.Titles
		if len(titles) > iconTitlesCap {
			titles = titles[:iconTitlesCap]
		}
		if len(titles) > 0 {
			user.WriteString("\nRecent conversations:")
			for _, t := range titles {
				user.WriteString("\n- ")
				user.WriteString(strings.TrimSpace(t))
			}
		}
	}
	return &model.LLMRequest{
		Config: &genai.GenerateContentConfig{
			SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: iconSystemPrompt}}},
			ThinkingConfig:    &genai.ThinkingConfig{ThinkingBudget: genai.Ptr[int32](0)},
		},
		Contents: []*genai.Content{{Role: "user", Parts: []*genai.Part{{Text: user.String()}}}},
	}
}

// parseIconKeywords reads the model's reply: keywords one per line or separated
// by commas/semicolons; list markers ("1.", "-", "•"), Markdown emphasis, quotes
// and a trailing ": explanation" stripped; lowercased; an item of more than 4
// words (a sentence) dropped; de-duplicated; at most iconKeywordsCap.
func parseIconKeywords(text string) []string {
	var out []string
	items := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == ',' || r == ';' })
	for _, item := range items {
		k := iconListMarker.ReplaceAllString(item, "")
		if i := strings.Index(k, ":"); i >= 0 {
			k = k[:i]
		}
		k = strings.Trim(k, "\"'`“”‘’*_ \t\r")
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" || len(strings.Fields(k)) > 4 {
			continue
		}
		dup := false
		for _, o := range out {
			if o == k {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, k)
		}
		if len(out) == iconKeywordsCap {
			break
		}
	}
	return out
}

// iconListMarker matches a leading list marker: a number followed by "." or ")"
// (so "3d" stays), or a bullet.
var iconListMarker = regexp.MustCompile(`^\s*(?:\d+[.)]\s*|[-*•·]\s+)`)
