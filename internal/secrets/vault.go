// Package secrets keeps passwords an agent may use but never see.
//
// The vault is one file per user root, encrypted under a passphrase only the
// user knows: the decrypted key lives in this process's memory, never on disk
// or in the environment. A key file or the OS keyring would not do, because the
// agent's own shell runs under the same Unix account and could read either.
//
// Every saved password carries the exact commands (Use) the user approved for
// it. The list is encrypted with the password, so editing the file cannot add a
// command.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// MinPassphrase is the shortest vault passphrase accepted, in characters. The
// file is readable by the agent's shell, so the passphrase must resist an
// offline search.
const MinPassphrase = 12

var (
	// ErrLocked: the vault's key is not in memory (server restarted, locked).
	ErrLocked = errors.New("the password vault is locked")
	// ErrBadPassphrase: the passphrase does not open the vault.
	ErrBadPassphrase = errors.New("wrong vault passphrase")
	// ErrNotFound: no password is saved under that name.
	ErrNotFound = errors.New("no saved password with that name")
	// ErrExists: the vault already exists.
	ErrExists = errors.New("the password vault already exists")
	// ErrNoVault: no vault was created yet.
	ErrNoVault = errors.New("no password vault yet")
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._@-]{0,63}$`)

// ValidName reports whether name can name a password.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Use is one command a password may be sent to.
type Use struct {
	// ID identifies the command and everything that decides what it does (see
	// Spec.UseID).
	ID string `json:"id"`
	// Command and Dir are what the user was shown.
	Command string    `json:"command"`
	Dir     string    `json:"dir"`
	Added   time.Time `json:"added"`
}

// Entry is a decrypted password with its approved commands.
type Entry struct {
	Value   string    `json:"value"`
	Uses    []Use     `json:"uses"`
	Created time.Time `json:"created"`
}

func (e Entry) allows(id string) bool {
	for _, u := range e.Uses {
		if u.ID == id {
			return true
		}
	}
	return false
}

type kdfParams struct {
	Salt    []byte `json:"salt"`
	Time    uint32 `json:"time"`
	Memory  uint32 `json:"memory_kib"`
	Threads uint8  `json:"threads"`
}

type vaultFile struct {
	Version int               `json:"version"`
	KDF     kdfParams         `json:"kdf"`
	Key     []byte            `json:"key"` // data key sealed under the passphrase
	Entries map[string][]byte `json:"entries"`
}

// Variables so tests can use a cheap derivation.
var (
	kdfTime    uint32 = 3
	kdfMemory  uint32 = 64 * 1024
	kdfThreads uint8  = 4
)

const (
	keyAAD   = "omnis-vault-key-v1"
	entryAAD = "omnis-vault-entry-v1\x00"
)

// Vault is one user's password file. Safe for concurrent use.
type Vault struct {
	path string
	mu   sync.Mutex
	key  []byte // nil while locked
	// opened is closed when the vault is unlocked; made by the first waiter.
	opened chan struct{}
	// needed names the passwords a task wanted while the vault was locked, kept
	// until it is unlocked so a browser opened later can still ask.
	needed map[string]bool
}

// Store hands out one Vault per state root, for the life of the process.
type Store struct {
	mu     sync.Mutex
	vaults map[string]*Vault
}

// NewStore returns an empty Store.
func NewStore() *Store { return &Store{vaults: map[string]*Vault{}} }

// In returns the vault of a state root ($OMNIS_HOME or a user's own root).
func (s *Store) In(root string) *Vault {
	root = filepath.Clean(root)
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.vaults[root]
	if v == nil {
		v = &Vault{path: filepath.Join(root, "secrets", "vault.json")}
		s.vaults[root] = v
	}
	return v
}

func (v *Vault) load() (*vaultFile, error) {
	data, err := os.ReadFile(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoVault
	}
	if err != nil {
		return nil, err
	}
	var f vaultFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("password vault %s is damaged: %w", v.path, err)
	}
	// The file is not trusted: bound what the derivation may cost.
	if f.Version != 1 || len(f.KDF.Salt) < 16 || f.KDF.Time < 1 || f.KDF.Time > 20 ||
		f.KDF.Memory < 8 || f.KDF.Memory > 1024*1024 || f.KDF.Threads < 1 {
		return nil, fmt.Errorf("password vault %s has an unsupported format", v.path)
	}
	if f.Entries == nil {
		f.Entries = map[string][]byte{}
	}
	return &f, nil
}

func (v *Vault) save(f *vaultFile) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(v.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vault-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), v.path)
}

func derive(pass string, k kdfParams) []byte {
	return argon2.IDKey([]byte(pass), k.Salt, k.Time, k.Memory, k.Threads, 32)
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func seal(key, plain []byte, aad string) ([]byte, error) {
	a, err := gcm(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(nonce, nonce, plain, []byte(aad)), nil
}

func open(key, sealed []byte, aad string) ([]byte, error) {
	a, err := gcm(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < a.NonceSize() {
		return nil, errors.New("truncated")
	}
	return a.Open(nil, sealed[:a.NonceSize()], sealed[a.NonceSize():], []byte(aad))
}

// Exists reports whether a vault was created.
func (v *Vault) Exists() bool {
	_, err := os.Stat(v.path)
	return err == nil
}

// Unlocked reports whether the vault's key is in memory.
func (v *Vault) Unlocked() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.key != nil
}

// CheckPassphrase reports why a new passphrase is refused, or nil.
func CheckPassphrase(pass string) error {
	if utf8.RuneCountInString(pass) < MinPassphrase {
		return fmt.Errorf("the passphrase needs at least %d characters", MinPassphrase)
	}
	return nil
}

// Create makes an empty vault under pass and leaves it unlocked.
func (v *Vault) Create(pass string) error {
	if err := CheckPassphrase(pass); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, err := os.Lstat(v.path); err == nil {
		return ErrExists
	}
	f := &vaultFile{
		Version: 1,
		KDF:     kdfParams{Salt: make([]byte, 16), Time: kdfTime, Memory: kdfMemory, Threads: kdfThreads},
		Entries: map[string][]byte{},
	}
	key := make([]byte, 32)
	if _, err := rand.Read(f.KDF.Salt); err != nil {
		return err
	}
	if _, err := rand.Read(key); err != nil {
		return err
	}
	var err error
	if f.Key, err = seal(derive(pass, f.KDF), key, keyAAD); err != nil {
		return err
	}
	if err := v.save(f); err != nil {
		return err
	}
	v.key = key
	return nil
}

// Unlock checks pass and keeps the vault's key in memory. It always checks, so
// it also serves to prove the user is the one approving something.
func (v *Vault) Unlock(pass string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, err := v.load()
	if err != nil {
		return err
	}
	key, err := open(derive(pass, f.KDF), f.Key, keyAAD)
	if err != nil || len(key) != 32 {
		return ErrBadPassphrase
	}
	v.key = key
	v.needed = nil
	if v.opened != nil {
		close(v.opened)
		v.opened = nil
	}
	return nil
}

// Need records that a task wants name from the locked vault and returns a
// channel closed once it is unlocked (nil when it already is).
func (v *Vault) Need(name string) <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.key != nil {
		return nil
	}
	if v.needed == nil {
		v.needed = map[string]bool{}
	}
	v.needed[name] = true
	if v.opened == nil {
		v.opened = make(chan struct{})
	}
	return v.opened
}

// Needed lists the passwords tasks wanted since the vault was locked, sorted.
func (v *Vault) Needed() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]string, 0, len(v.needed))
	for n := range v.needed {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Lock forgets the vault's key.
func (v *Vault) Lock() {
	v.mu.Lock()
	defer v.mu.Unlock()
	clear(v.key)
	v.key = nil
}

// Names lists the saved passwords, sorted. It works on a locked vault.
func (v *Vault) Names() ([]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, err := v.load()
	if errors.Is(err, ErrNoVault) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(f.Entries))
	for n := range f.Entries {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// Get returns a saved password. Its value must never reach the model.
func (v *Vault) Get(name string) (Entry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, err := v.load()
	if err != nil {
		return Entry{}, err
	}
	return v.entry(f, name)
}

func (v *Vault) entry(f *vaultFile, name string) (Entry, error) {
	sealed, ok := f.Entries[name]
	if !ok {
		return Entry{}, ErrNotFound
	}
	if v.key == nil {
		return Entry{}, ErrLocked
	}
	plain, err := open(v.key, sealed, entryAAD+name)
	if err != nil {
		return Entry{}, fmt.Errorf("saved password %q cannot be decrypted: the vault file was changed outside omnis", name)
	}
	var e Entry
	if err := json.Unmarshal(plain, &e); err != nil {
		return Entry{}, fmt.Errorf("saved password %q is damaged", name)
	}
	return e, nil
}

// update rewrites one entry under the lock; fn gets the current entry (zero
// with found=false when there is none).
func (v *Vault) update(name string, fn func(e *Entry, found bool) error) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, err := v.load()
	if err != nil {
		return err
	}
	if v.key == nil {
		return ErrLocked
	}
	e, err := v.entry(f, name)
	found := err == nil
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err := fn(&e, found); err != nil {
		return err
	}
	plain, err := json.Marshal(e)
	if err != nil {
		return err
	}
	defer clear(plain)
	if f.Entries[name], err = seal(v.key, plain, entryAAD+name); err != nil {
		return err
	}
	return v.save(f)
}

// Put saves (or replaces) a password and approves use for it. Commands
// approved earlier under the same name are kept.
func (v *Vault) Put(name, value string, use Use) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid name %q", name)
	}
	if value == "" {
		return errors.New("the password is empty")
	}
	return v.update(name, func(e *Entry, found bool) error {
		if !found {
			e.Created = time.Now().UTC()
		}
		e.Value = value
		addUse(e, use)
		return nil
	})
}

// Approve lets a saved password be sent to one more command.
func (v *Vault) Approve(name string, use Use) error {
	return v.update(name, func(e *Entry, found bool) error {
		if !found {
			return ErrNotFound
		}
		addUse(e, use)
		return nil
	})
}

func addUse(e *Entry, use Use) {
	if e.allows(use.ID) {
		return
	}
	use.Added = time.Now().UTC()
	e.Uses = append(e.Uses, use)
}

// Revoke withdraws one approved command.
func (v *Vault) Revoke(name, useID string) error {
	return v.update(name, func(e *Entry, found bool) error {
		if !found {
			return ErrNotFound
		}
		for i, u := range e.Uses {
			if u.ID == useID {
				e.Uses = append(e.Uses[:i], e.Uses[i+1:]...)
				return nil
			}
		}
		return ErrNotFound
	})
}

// Delete removes a saved password. It works on a locked vault.
func (v *Vault) Delete(name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, err := v.load()
	if err != nil {
		return err
	}
	if _, ok := f.Entries[name]; !ok {
		return ErrNotFound
	}
	delete(f.Entries, name)
	delete(v.needed, name)
	return v.save(f)
}
