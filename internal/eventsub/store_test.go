package eventsub

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	stores, err := LoadAll(home, true, "", seg)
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
	stores, _ = LoadAll(home, false, "web-user", seg)
	if len(stores) != 1 || stores[0].Owner() != "web-user" {
		t.Fatalf("single: %d", len(stores))
	}
	if len(NewID()) != 32 {
		t.Fatal("id")
	}
}

func TestWriteFailureKeepsOriginal(t *testing.T) {
	root := t.TempDir()
	s := StoreIn(root, "o")
	if err := s.Put(Subscription{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "event_subscriptions.json")
	before, _ := os.ReadFile(p)
	old := writeTemp
	writeTemp = func(f *os.File, data []byte) error {
		f.Write(data[:len(data)/2])
		return io.ErrShortWrite
	}
	defer func() { writeTemp = old }()
	if err := s.Put(Subscription{ID: "b"}); err == nil {
		t.Fatal("expected error")
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatalf("file changed: %s", after)
	}
	ents, _ := os.ReadDir(root)
	if len(ents) != 1 {
		t.Fatalf("temp file left: %v", ents)
	}
}

func TestStoreRefusesOtherOwnersFile(t *testing.T) {
	root := t.TempDir()
	if err := StoreIn(root, "alice").Put(Subscription{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "event_subscriptions.json")
	before, _ := os.ReadFile(p)
	bob := StoreIn(root, "bob")
	if err := bob.Put(Subscription{ID: "b"}); err == nil {
		t.Fatal("put should fail")
	}
	if _, err := bob.List(); err == nil {
		t.Fatal("list should fail")
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatal("file changed")
	}
}

func TestPutValidatesOwner(t *testing.T) {
	s := StoreIn(t.TempDir(), "alice")
	if err := s.Put(Subscription{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get("a")
	if got.Owner != "alice" {
		t.Fatalf("owner %q", got.Owner)
	}
	if err := s.Put(Subscription{ID: "b", Owner: "bob"}); err == nil {
		t.Fatal("expected owner mismatch error")
	}
}

func TestLoadAllSingleUserUsesGivenOwner(t *testing.T) {
	home := t.TempDir()
	if err := StoreIn(home, "web-user").Put(Subscription{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	st, err := LoadAll(home, false, "web-user", seg)
	if err != nil || len(st) != 1 || st[0].Owner() != "web-user" {
		t.Fatalf("%v %v", st, err)
	}
	os.WriteFile(filepath.Join(home, "event_subscriptions.json"), []byte("{bad"), 0o600)
	st, err = LoadAll(home, false, "web-user", seg)
	if err != nil || len(st) != 0 {
		t.Fatalf("corrupt: %v %v", st, err)
	}
}

func TestConcurrentHandlesSameFile(t *testing.T) {
	root := t.TempDir()
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := StoreIn(root, "o").Put(Subscription{ID: fmt.Sprint(i)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	l, err := StoreIn(root, "o").List()
	if err != nil || len(l) != n {
		t.Fatalf("%d %v", len(l), err)
	}
}

// A store recorded under another owner (the configured single user changed)
// says so plainly, at boot and on every read.
func TestForeignOwnerStoreHint(t *testing.T) {
	home := t.TempDir()
	if err := StoreIn(home, "alice").Put(Subscription{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	const want = `event_subscriptions.json belongs to "alice", configured user is "bob": rename or remove it`
	_, err := StoreIn(home, "bob").List()
	if err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, ErrForeignOwner) {
		t.Fatalf("List: %v", err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	st, err := LoadAll(home, false, "bob", seg)
	if err != nil || len(st) != 0 {
		t.Fatalf("LoadAll: %v %v", st, err)
	}
	if n := strings.Count(buf.String(), want); n != 1 {
		t.Fatalf("boot log (%d hints): %s", n, buf.String())
	}
}
