package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestParseIconKeywords(t *testing.T) {
	in := "1. leaf\n- \"tree\"\n• Nature\n\nThe best icons are these ones for you\nleaf\n"
	got := parseIconKeywords(in)
	if !slices.Equal(got, []string{"leaf", "tree", "nature"}) {
		t.Fatalf("parseIconKeywords = %v", got)
	}
	var many strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&many, "k%d\n", i)
	}
	if got := parseIconKeywords(many.String()); len(got) != 12 {
		t.Fatalf("len = %d, want 12", len(got))
	}
}

func TestBuildIconRequestCapsAndReasoningOff(t *testing.T) {
	long := strings.Repeat("é", 3000)
	var titles []string
	for i := 0; i < 30; i++ {
		titles = append(titles, fmt.Sprintf("title-%02d", i))
	}
	req := buildIconRequest(IconInput{Name: "Veille", Instructions: long, Titles: titles})
	if tc := req.Config.ThinkingConfig; tc == nil || tc.ThinkingBudget == nil || *tc.ThinkingBudget != 0 {
		t.Fatal("ThinkingBudget must be 0")
	}
	txt := reqText(req)
	if n := strings.Count(txt, "é"); n != 2000 {
		t.Fatalf("instructions runes = %d, want 2000", n)
	}
	if !strings.Contains(txt, "title-19") || strings.Contains(txt, "title-20") {
		t.Fatal("titles must be capped at 20")
	}
	if !strings.Contains(txt, "Collection: Veille") {
		t.Fatal("missing collection name")
	}
	q := reqText(buildIconRequest(IconInput{Query: "voiture"}))
	if !strings.Contains(q, "voiture") || strings.Contains(q, "Collection:") {
		t.Fatalf("search prompt = %q", q)
	}
}

func TestSuggestIconKeywordsUsesFakeModel(t *testing.T) {
	lm := &capLLM{text: "leaf\ntree"}
	got, err := suggestIconKeywordsWith(context.Background(), lm, IconInput{Name: "Veille"})
	if err != nil || !slices.Equal(got, []string{"leaf", "tree"}) {
		t.Fatalf("got %v err %v", got, err)
	}
}

func TestParseIconKeywordsCommaListAndMarkdown(t *testing.T) {
	got := parseIconKeywords("plant, leaf, tree, garden, nature")
	if !slices.Equal(got, []string{"plant", "leaf", "tree", "garden", "nature"}) {
		t.Fatalf("comma list = %v", got)
	}
	got = parseIconKeywords("**plant**\n- _leaf_: the main idea\n3d")
	if !slices.Equal(got, []string{"plant", "leaf", "3d"}) {
		t.Fatalf("markdown = %v", got)
	}
}
