package skills

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/adk/v2/tool/skilltoolset/skill"
)

type envKey struct{}

func TestExtraDirsForFiltersPerContext(t *testing.T) {
	local := isolateSkills(t)
	writeSkill(t, filepath.Join(local, "x"), "x")
	root := t.TempDir()
	dirA, dirB := filepath.Join(root, "a"), filepath.Join(root, "b")
	writeSkill(t, filepath.Join(dirA, "a-skill"), "a-skill")
	writeSkill(t, filepath.Join(dirB, "b-skill"), "b-skill")
	o := ToolsetOptions{
		ExtraDirs: []string{dirA, dirB},
		ExtraDirsFor: func(ctx context.Context) []string {
			if v, _ := ctx.Value(envKey{}).(string); v == "a" {
				return []string{dirA}
			}
			if v, _ := ctx.Value(envKey{}).(string); v == "b" {
				return []string{dirB}
			}
			return nil
		},
	}
	src, _ := newSkillSource(nil, o)
	names := func(ctx context.Context) []string {
		fms, err := src.ListFrontmatters(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range fms {
			out = append(out, f.Name)
		}
		slices.Sort(out)
		return out
	}
	ctxA := context.WithValue(context.Background(), envKey{}, "a")
	ctxB := context.WithValue(context.Background(), envKey{}, "b")
	if got := names(ctxA); !slices.Equal(got, []string{"a-skill", "x"}) {
		t.Fatalf("ctx A: %v", got)
	}
	if got := names(ctxB); !slices.Equal(got, []string{"b-skill", "x"}) {
		t.Fatalf("ctx B: %v", got)
	}
	if got := names(context.Background()); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("no env: %v", got)
	}
	if got := names(nil); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("nil ctx: %v", got)
	}
	// Loading B's skill from ctx A is not found, in every loader.
	if _, err := src.LoadFrontmatter(ctxA, "b-skill"); !errors.Is(err, skill.ErrSkillNotFound) {
		t.Fatalf("LoadFrontmatter: %v", err)
	}
	if _, err := src.LoadInstructions(ctxA, "b-skill"); err == nil {
		t.Fatal("LoadInstructions of another environment's skill succeeded")
	}
	if _, err := src.ListResources(ctxA, "b-skill", ""); err == nil {
		t.Fatal("ListResources of another environment's skill succeeded")
	}
	if _, err := src.LoadResource(ctxA, "b-skill", "SKILL.md"); err == nil {
		t.Fatal("LoadResource of another environment's skill succeeded")
	}
	// ...and found from its own.
	if _, err := src.LoadInstructions(ctxB, "b-skill"); err != nil {
		t.Fatal(err)
	}
	rc, err := src.LoadResource(ctxB, "b-skill", "SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(rc)
	rc.Close()
}
