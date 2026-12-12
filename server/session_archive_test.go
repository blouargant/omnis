package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/askuser"
	"github.com/blouargant/omnis/internal/sessions"
)

func TestDeleteCollectionKeepsArchivedSessionsName(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	if _, _, err := sessions.AddCollection("Projet X"); err != nil {
		t.Fatal(err)
	}
	reg := sessions.NewEmptyRegistry()
	active := reg.New("")
	active.Collection = "Projet X"
	archived := reg.New("")
	archived.Collection = "Projet X"
	for _, id := range []string{active.ID, archived.ID} {
		f := &sessions.ConversationFile{Collection: "Projet X", Turns: []sessions.ConversationTurn{{UserText: "q", AssistantText: "a"}}}
		if err := sessions.SaveConversationFile(id, f); err != nil {
			t.Fatal(err)
		}
	}
	if !reg.SetArchived(archived.ID, true) {
		t.Fatal("archive failed")
	}

	engine := newEngine(serverDeps{Registry: reg, rootCtx: context.Background()})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/collections/Projet%20X", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE status %d: %s", w.Code, w.Body.String())
	}
	if m, _ := reg.Snapshot(active.ID); m.Collection != "" {
		t.Fatalf("active session collection = %q, want General", m.Collection)
	}
	if m, _ := reg.Snapshot(archived.ID); m.Collection != "Projet X" {
		t.Fatalf("archived session collection = %q, want kept", m.Collection)
	}
	// The active fallback persists from a goroutine; wait for it.
	deadline := time.Now().Add(3 * time.Second)
	for {
		f, err := sessions.LoadConversationFile(active.ID)
		if err == nil && f.Collection == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("active session fallback not persisted: %+v %v", f, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	f, err := sessions.LoadConversationFile(archived.ID)
	if err != nil || f.Collection != "Projet X" {
		t.Fatalf("archived file collection = %+v, %v; want Projet X", f, err)
	}
}

func TestSessionBusyReason(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	reg := sessions.NewEmptyRegistry()
	m := reg.New("")
	d := serverDeps{Registry: reg, RunGuard: newSessionRunGuard(), AskUserRegistry: askuser.NewRegistry()}
	if r := sessionBusyReason(d, m.ID); r != "" {
		t.Fatalf("idle = %q", r)
	}
	release, ok := d.RunGuard.tryAcquire(m.ID)
	if !ok {
		t.Fatal("tryAcquire failed")
	}
	if r := sessionBusyReason(d, m.ID); r != "turn" {
		t.Fatalf("running turn = %q", r)
	}
	release()
	if r := sessionBusyReason(d, m.ID); r != "" {
		t.Fatalf("after release = %q", r)
	}
	d.AskUserRegistry.Restore(askuser.Question{ID: "q1", SessionID: m.ID, Kind: askuser.KindText, Prompt: "?"},
		func(askuser.Question, askuser.Answer) {})
	if r := sessionBusyReason(d, m.ID); r != "question" {
		t.Fatalf("pending question = %q", r)
	}
}

func TestCollectionResolverIgnoresArchived(t *testing.T) {
	root := t.TempDir()
	t.Setenv("OMNIS_HOME", root)
	if _, _, err := sessions.AddCollection("Projet X"); err != nil {
		t.Fatal(err)
	}
	reg := sessions.NewEmptyRegistry()
	m := reg.New("")
	m.Collection = "Projet X"
	resolve := collectionResolver(reg, func(string) string { return root })
	if got := resolve(m.ID); got != "Projet X" {
		t.Fatalf("active collection resolves to %q", got)
	}
	if _, err := sessions.CollectionsIn(root).ArchiveCollection("Projet X"); err != nil {
		t.Fatal(err)
	}
	if got := resolve(m.ID); got != "" {
		t.Fatalf("archived collection resolves to %q, want General", got)
	}
}

func TestCollectionResolverKeepsNameOnLoadError(t *testing.T) {
	root := t.TempDir()
	t.Setenv("OMNIS_HOME", root)
	if _, _, err := sessions.AddCollection("Projet X"); err != nil {
		t.Fatal(err)
	}
	reg := sessions.NewEmptyRegistry()
	m := reg.New("")
	m.Collection = "projet x"
	resolve := collectionResolver(reg, func(string) string { return root })
	if err := os.WriteFile(sessions.CollectionsIn(root).CollectionsPath(), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolve(m.ID); got == "" {
		t.Fatal("a collections.json read error must not send the chat to General")
	}
}
