package toolmedia

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRefsParsesMaps(t *testing.T) {
	want := []MediaRef{{Kind: "image", MIME: "image/png", File: "c-1.png", Path: "/x/c-1.png", Bytes: 12, Index: 1}}
	if got := Refs(map[string]any{Key: want}); !reflect.DeepEqual(got, want) {
		t.Fatalf("typed: %+v", got)
	}
	raw, _ := json.Marshal(map[string]any{Key: want})
	var round map[string]any
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatal(err)
	}
	if got := Refs(round); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: %+v", got)
	}
	if Refs(map[string]any{"output": "x"}) != nil || Refs(map[string]any{Key: "bad"}) != nil {
		t.Fatal("expected nil")
	}
}
