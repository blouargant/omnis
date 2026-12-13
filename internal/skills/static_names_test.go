package skills

import (
	"context"
	"slices"
	"testing"
)

func TestStaticToolNamesOfSkillToolset(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	ts, err := ToolsetFor(context.Background(), nil, ToolsetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := StaticToolNames(ts)
	for _, want := range []string{"list_skills", "load_skill", "load_skill_resource"} {
		if !slices.Contains(got, want) {
			t.Fatalf("%q missing from %v", want, got)
		}
	}
	if StaticToolNames(nil) != nil {
		t.Fatal("non-skill toolset has names")
	}
}
