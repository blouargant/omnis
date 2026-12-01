// Package eventsub is the per-owner durable store of MCP event subscriptions.
package eventsub

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	fileName = "event_subscriptions.json"
	// MaxPerOwner is the number of subscriptions one owner may hold.
	MaxPerOwner = 50
)

// ErrTooMany is returned when inserting past MaxPerOwner.
var ErrTooMany = errors.New("eventsub: too many subscriptions")

// ErrForeignOwner is matched (errors.Is) by the error of a store whose file
// was recorded under another owner — typically the configured single user
// changed.
var ErrForeignOwner = errors.New("eventsub: subscriptions file of another user")

type foreignOwnerError struct{ path, recorded, owner string }

func (e *foreignOwnerError) Error() string {
	return fmt.Sprintf("%s belongs to %q, configured user is %q: rename or remove it", e.path, e.recorded, e.owner)
}

func (e *foreignOwnerError) Is(target error) bool { return target == ErrForeignOwner }

type Kind string

const (
	KindChat     Kind = "chat"
	KindStanding Kind = "standing"
)

type Status string

const (
	StatusActive      Status = "active"
	StatusNeedsSignIn Status = "needs_sign_in"
	StatusNeedsInput  Status = "needs_input"
	StatusUnsupported Status = "unsupported"
	StatusError       Status = "error"
	StatusExpired     Status = "expired"
	StatusPaused      Status = "paused"
)

// Subscription is one event subscription of one owner.
type Subscription struct {
	ID           string              `json:"id"`
	Owner        string              `json:"owner"`
	Server       string              `json:"server"`
	Event        string              `json:"event"`
	Arguments    map[string]any      `json:"arguments,omitempty"`
	Match        map[string][]string `json:"match,omitempty"`
	Kind         Kind                `json:"kind"`
	SessionID    string              `json:"session_id,omitempty"`
	Note         string              `json:"note,omitempty"`
	Instructions string              `json:"instructions,omitempty"`
	Squad        string              `json:"squad,omitempty"`
	Collection   string              `json:"collection,omitempty"`
	Once         bool                `json:"once,omitempty"`
	Cursor       *string             `json:"cursor,omitempty"`
	SeenIDs      []string            `json:"seen_ids,omitempty"`
	Status       Status              `json:"status"`
	LastError    string              `json:"last_error,omitempty"`
	CreatedAt    time.Time           `json:"created_at"`
	ExpiresAt    time.Time           `json:"expires_at,omitempty"`
	LastEventAt  time.Time           `json:"last_event_at,omitempty"`
}

type fileData struct {
	Owner         string         `json:"owner"`
	Subscriptions []Subscription `json:"subscriptions"`
}

var (
	locksMu sync.Mutex
	locks   = map[string]*sync.Mutex{}
)

func lockFor(path string) *sync.Mutex {
	locksMu.Lock()
	defer locksMu.Unlock()
	m := locks[path]
	if m == nil {
		m = &sync.Mutex{}
		locks[path] = m
	}
	return m
}

// Store persists one owner's subscriptions in <root>/event_subscriptions.json.
type Store struct {
	path  string
	owner string
}

// StoreIn returns the store of owner rooted at root.
func StoreIn(root, owner string) *Store {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return &Store{path: filepath.Join(filepath.Clean(root), fileName), owner: owner}
}

// Owner is the login the store belongs to.
func (s *Store) Owner() string { return s.owner }

// NewID returns a random 16-byte hex id.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// read needs the file lock. Only a missing file reads as empty, so writers
// never rewrite (and wipe) a file they could not parse.
func (s *Store) read() (fileData, error) {
	var f fileData
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return fileData{Owner: s.owner}, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		return fileData{}, fmt.Errorf("eventsub: read %s: %w", s.path, err)
	}
	if f.Owner != "" && f.Owner != s.owner {
		return fileData{}, &foreignOwnerError{path: s.path, recorded: f.Owner, owner: s.owner}
	}
	return f, nil
}

func (s *Store) write(f fileData) error {
	f.Owner = s.owner
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), fileName+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	err = tmp.Chmod(0o600)
	if err == nil {
		err = writeTemp(tmp, data)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, s.path)
	}
	if err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// writeTemp writes and syncs the temp file; a variable so tests can inject a
// failure.
var writeTemp = func(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// List returns every subscription.
func (s *Store) List() ([]Subscription, error) {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	return f.Subscriptions, err
}

// Get returns one subscription.
func (s *Store) Get(id string) (Subscription, bool, error) {
	list, err := s.List()
	if err != nil {
		return Subscription{}, false, err
	}
	for _, x := range list {
		if x.ID == id {
			return x, true, nil
		}
	}
	return Subscription{}, false, nil
}

// Put inserts or replaces a subscription by id.
func (s *Store) Put(sub Subscription) error {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	if sub.Owner == "" {
		sub.Owner = s.owner
	} else if sub.Owner != s.owner {
		return fmt.Errorf("eventsub: subscription owner %q does not match store owner %q", sub.Owner, s.owner)
	}
	f, err := s.read()
	if err != nil {
		return err
	}
	for i := range f.Subscriptions {
		if f.Subscriptions[i].ID == sub.ID {
			f.Subscriptions[i] = sub
			return s.write(f)
		}
	}
	if len(f.Subscriptions) >= MaxPerOwner {
		return ErrTooMany
	}
	f.Subscriptions = append(f.Subscriptions, sub)
	return s.write(f)
}

// Delete removes a subscription; a missing id is not an error.
func (s *Store) Delete(id string) error {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	out := f.Subscriptions[:0]
	found := false
	for _, x := range f.Subscriptions {
		if x.ID == id {
			found = true
			continue
		}
		out = append(out, x)
	}
	if !found {
		return nil
	}
	f.Subscriptions = out
	return s.write(f)
}

// LoadAll returns the stores to watch at boot. Outside cookie mode that is
// home's own store for singleOwner (a corrupt file is skipped, logged); in cookie mode every users/*/ file whose recorded owner
// maps (through segment) to its directory name.
func LoadAll(home string, cookieMode bool, singleOwner string, segment func(login string) string) ([]*Store, error) {
	if !cookieMode {
		st := StoreIn(home, singleOwner)
		if _, err := os.Stat(st.path); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if _, err := st.List(); err != nil {
			log.Printf("eventsub: event subscriptions not loaded: %v", err)
			return nil, nil
		}
		return []*Store{st}, nil
	}
	dirs, err := os.ReadDir(filepath.Join(home, "users"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Store
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		root := filepath.Join(home, "users", d.Name())
		b, err := os.ReadFile(filepath.Join(root, fileName))
		if err != nil {
			continue
		}
		var f fileData
		if err := json.Unmarshal(b, &f); err != nil {
			log.Printf("eventsub: skipping %s: %v", root, err)
			continue
		}
		if f.Owner == "" || segment(f.Owner) != d.Name() {
			log.Printf("eventsub: skipping %s: recorded owner %q does not map to this directory", root, f.Owner)
			continue
		}
		out = append(out, StoreIn(root, f.Owner))
	}
	return out, nil
}
