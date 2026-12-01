package eventsub

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func seg(l string) string { return strings.ToLower(strings.ReplaceAll(l, "@", "_")) }

func TestStoreRoundTrip(t *testing.T) {
	root := t.TempDir()
	s := StoreIn(root, "alice")
	cur := "c1"
	sub := Subscription{ID: "a", Owner: "alice", Server: "srv", Event: "ev", Kind: KindChat,
		Arguments: map[string]any{"x": "y"}, Match: map[string][]string{"k": {"v"}},
		Cursor: &cur, Status: StatusActive, CreatedAt: time.Now().UTC()}
	if err := s.Put(sub); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(root, "event_subscriptions.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat %v %v", fi, err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "event_subscriptions.json"))
	if !strings.Contains(string(b), `"owner":"alice"`) {
		t.Fatalf("owner not recorded: %s", b)
	}
	got, ok, err := StoreIn(root, "alice").Get("a")
	if err != nil || !ok || got.Server != "srv" || *got.Cursor != "c1" || got.Match["k"][0] != "v" {
		t.Fatalf("got %+v %v %v", got, ok, err)
	}
	l, _ := s.List()
	if len(l) != 1 {
		t.Fatal(len(l))
	}
	if err := s.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get("a"); ok {
		t.Fatal("still there")
	}
}

func TestStoreLimit(t *testing.T) {
	s := StoreIn(t.TempDir(), "o")
	for i := 0; i < MaxPerOwner; i++ {
		if err := s.Put(Subscription{ID: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Put(Subscription{ID: "extra"}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("got %v", err)
	}
	if err := s.Put(Subscription{ID: "3", Note: "n"}); err != nil {
		t.Fatalf("replace: %v", err)
	}
}

func TestStoreCorruptFileRefusesWrite(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "event_subscriptions.json")
	os.WriteFile(p, []byte("{not json"), 0o600)
	s := StoreIn(root, "o")
	if err := s.Put(Subscription{ID: "a"}); err == nil {
		t.Fatal("expected error")
	}
	if b, _ := os.ReadFile(p); string(b) != "{not json" {
		t.Fatalf("file changed: %s", b)
	}
}

func TestLoadAllCookieModeChecksOwner(t *testing.T) {
	home := t.TempDir()
	if err := StoreIn(filepath.Join(home, "users", seg("Alice")), "Alice").Put(Subscription{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	// a file copied into another user's directory
	if err := StoreIn(filepath.Join(home, "users", "bob"), "Alice").Put(Subscription{ID: "b"}); err != nil {
		t.Fatal(err)
	}
	stores, err := LoadAll(home, true, seg)
	if err != nil {
		t.Fatal(err)
	}
	if len(stores) != 1 || stores[0].Owner() != "Alice" {
		t.Fatalf("got %d stores", len(stores))
	}
	// single-user mode
	if err := StoreIn(home, "web-user").Put(Subscription{ID: "c"}); err != nil {
		t.Fatal(err)
	}
	stores, _ = LoadAll(home, false, seg)
	if len(stores) != 1 || stores[0].Owner() != "web-user" {
		t.Fatalf("single: %d", len(stores))
	}
	if len(NewID()) != 32 {
		t.Fatal("id")
	}
}
