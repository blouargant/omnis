package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func writeTmp(t *testing.T, name, s string) string {
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestJudgeStopJSONShape(t *testing.T) {
	task := writeTmp(t, "task", "Write hello.txt")
	text := writeTmp(t, "text", "Tell me to continue and I'll write it.")
	var gotTask, gotText string
	fake := func(_ context.Context, tk, tx string) (bool, string, bool, int64, int64) {
		gotTask, gotText = tk, tx
		return true, "asks permission", true, 12, 3
	}
	var out bytes.Buffer
	if err := judgeStop(context.Background(), []string{"--task", task, "--text", text}, fake, &out); err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("not json: %q", out.String())
	}
	if r["stopped"] != true || r["reason"] != "asks permission" || r["ok"] != true ||
		r["prompt_tokens"] != float64(12) || r["output_tokens"] != float64(3) {
		t.Errorf("bad record: %v", r)
	}
	if s, _ := r["regex"].(string); s == "" {
		t.Errorf("regex verdict should be non-empty: %v", r)
	}
	if gotTask != "Write hello.txt" || !strings.Contains(gotText, "Tell me") {
		t.Errorf("fake got %q %q", gotTask, gotText)
	}
}

func TestJudgeStopCutsTextOnRuneBoundary(t *testing.T) {
	task := writeTmp(t, "task", "t")
	text := writeTmp(t, "text", strings.Repeat("é", 3000)) // 6000 bytes
	var got string
	fake := func(_ context.Context, _, tx string) (bool, string, bool, int64, int64) {
		got = tx
		return false, "", true, 0, 0
	}
	if err := judgeStop(context.Background(), []string{"--task", task, "--text", text}, fake, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(got) > 4000 || !utf8.ValidString(got) {
		t.Errorf("len=%d valid=%v", len(got), utf8.ValidString(got))
	}
}

func TestJudgeStopMissingFile(t *testing.T) {
	fake := func(context.Context, string, string) (bool, string, bool, int64, int64) { return false, "", true, 0, 0 }
	err := judgeStop(context.Background(), []string{"--task", "/nonexistent/x", "--text", "/nonexistent/y"}, fake, &bytes.Buffer{})
	if err == nil {
		t.Fatal("want error")
	}
	if err := judgeStop(context.Background(), []string{"--task", "a"}, fake, &bytes.Buffer{}); err == nil {
		t.Fatal("want error for missing --text")
	}
}

func TestJudgeStopCarriesJudgeError(t *testing.T) {
	task := writeTmp(t, "task", "t")
	text := writeTmp(t, "text", "x")
	fake := func(context.Context, string, string) (bool, string, bool, int64, int64) {
		return false, "judge error: boom 503", false, 0, 0
	}
	var out bytes.Buffer
	if err := judgeStop(context.Background(), []string{"--task", task, "--text", text}, fake, &out); err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r["ok"] != false || r["reason"] != "judge error: boom 503" {
		t.Errorf("bad record: %v", r)
	}
}
