package collicons

import (
	"slices"
	"testing"
)

func TestCatalogueLoaded(t *testing.T) {
	if Count() < 2000 {
		t.Fatalf("Count() = %d, want > 2000", Count())
	}
	for _, n := range []string{"folder", "leaf"} {
		if !Valid(n) {
			t.Errorf("Valid(%q) = false", n)
		}
	}
	for _, n := range []string{"nope-xyz", "", "../x"} {
		if Valid(n) {
			t.Errorf("Valid(%q) = true", n)
		}
	}
}

func TestRankExactNameFirst(t *testing.T) {
	if got := Rank([]string{"leaf"}, 3); len(got) == 0 || got[0] != "leaf" {
		t.Fatalf("Rank(leaf) = %v", got)
	}
}

func TestRankEarlierKeywordWins(t *testing.T) {
	if got := Rank([]string{"car", "leaf"}, 1); !slices.Equal(got, []string{"car"}) {
		t.Fatalf("Rank(car, leaf) = %v", got)
	}
}

func TestRankTagMatch(t *testing.T) {
	if got := Rank([]string{"vehicle"}, 10); !slices.Contains(got, "car") {
		t.Fatalf("Rank(vehicle) = %v, want car", got)
	}
}

func TestRankDedupAndLimit(t *testing.T) {
	got := Rank([]string{"leaf", "leaf", "plant", "nature"}, 5)
	if len(got) > 5 {
		t.Fatalf("len = %d", len(got))
	}
	seen := map[string]bool{}
	for _, n := range got {
		if seen[n] {
			t.Fatalf("duplicate %q in %v", n, got)
		}
		seen[n] = true
	}
	if got := Rank([]string{"zzqqxx"}, 5); len(got) != 0 {
		t.Fatalf("unknown keyword gave %v", got)
	}
	if got := Rank(nil, 5); len(got) != 0 {
		t.Fatalf("nil keywords gave %v", got)
	}
}

func TestRankCaseAndSpace(t *testing.T) {
	if got := Rank([]string{" LEAF "}, 1); !slices.Equal(got, []string{"leaf"}) {
		t.Fatalf("Rank( LEAF ) = %v", got)
	}
}
