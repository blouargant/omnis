package secrets

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

const pass = "correct horse battery"

func init() { kdfTime, kdfMemory, kdfThreads = 1, 64, 1 }

func newVault(t *testing.T) (*Vault, string) {
	t.Helper()
	root := t.TempDir()
	v := NewStore().In(root)
	if err := v.Create(pass); err != nil {
		t.Fatal(err)
	}
	return v, root
}

func TestVaultSurvivesRestartLocked(t *testing.T) {
	v, root := newVault(t)
	if err := v.Put("nas", "hunter2-secret", Use{ID: "u1", Command: "ssh nas"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(v.path)
	if bytes.Contains(data, []byte("hunter2")) || bytes.Contains(data, []byte("ssh nas")) {
		t.Fatal("the file shows the password or its commands")
	}
	if st, _ := os.Stat(v.path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}

	again := NewStore().In(root) // a new process
	if _, err := again.Get("nas"); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked vault answered %v", err)
	}
	if names, _ := again.Names(); len(names) != 1 || names[0] != "nas" {
		t.Fatalf("names %v", names)
	}
	if err := again.Unlock("wrong passphrase"); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("got %v", err)
	}
	if again.Unlocked() {
		t.Fatal("a wrong passphrase unlocked the vault")
	}
	if err := again.Unlock(pass); err != nil {
		t.Fatal(err)
	}
	e, err := again.Get("nas")
	if err != nil || e.Value != "hunter2-secret" || !e.allows("u1") || e.allows("u2") {
		t.Fatalf("%+v %v", e, err)
	}
	again.Lock()
	if _, err := again.Get("nas"); !errors.Is(err, ErrLocked) {
		t.Fatalf("after Lock: %v", err)
	}
}

// Swapping two entries in the file would send one password to the other's
// approved commands.
func TestVaultRejectsSwappedEntries(t *testing.T) {
	v, _ := newVault(t)
	_ = v.Put("a", "value-a", Use{ID: "ua"})
	_ = v.Put("b", "value-b", Use{ID: "ub"})
	var f vaultFile
	data, _ := os.ReadFile(v.path)
	_ = json.Unmarshal(data, &f)
	f.Entries["a"], f.Entries["b"] = f.Entries["b"], f.Entries["a"]
	data, _ = json.Marshal(f)
	_ = os.WriteFile(v.path, data, 0o600)
	if _, err := v.Get("a"); err == nil {
		t.Fatal("a swapped entry was accepted")
	}
}

func TestVaultRevokeAndDelete(t *testing.T) {
	v, _ := newVault(t)
	_ = v.Put("a", "value-a", Use{ID: "u1"})
	_ = v.Approve("a", Use{ID: "u2"})
	if err := v.Revoke("a", "u1"); err != nil {
		t.Fatal(err)
	}
	if e, _ := v.Get("a"); e.allows("u1") || !e.allows("u2") {
		t.Fatalf("%+v", e.Uses)
	}
	v.Lock()
	if err := v.Delete("a"); err != nil {
		t.Fatalf("delete on a locked vault: %v", err)
	}
	if err := v.Delete("a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestVaultCreateRules(t *testing.T) {
	v := NewStore().In(t.TempDir())
	if err := v.Create("short"); err == nil {
		t.Fatal("a short passphrase was accepted")
	}
	if err := v.Create(pass); err != nil {
		t.Fatal(err)
	}
	if err := v.Create(pass); !errors.Is(err, ErrExists) {
		t.Fatalf("got %v", err)
	}
}
