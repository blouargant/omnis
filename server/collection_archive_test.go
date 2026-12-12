package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/sessions"
)

type archFixture struct {
	t      *testing.T
	d      serverDeps
	engine *gin.Engine
}

func newArchFixture(t *testing.T, collections ...string) *archFixture {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
	for _, n := range collections {
		if _, _, err := sessions.AddCollection(n); err != nil {
			t.Fatal(err)
		}
	}
	d := serverDeps{
		Registry: sessions.NewEmptyRegistry(), RunGuard: newSessionRunGuard(),
		PushEvents: newSessionPushBroadcaster(), rootCtx: context.Background(),
	}
	return &archFixture{t: t, d: d, engine: newEngine(d)}
}

// session files a persisted session under collection, last used ageMin ago.
func (f *archFixture) session(coll string, ageMin int) string {
	f.t.Helper()
	m := f.d.Registry.New("")
	m.Collection = coll
	m.LastUsedAt = time.Now().Add(-time.Duration(ageMin) * time.Minute)
	if err := sessions.SaveConversationFile(m.ID, &sessions.ConversationFile{
		Collection: coll, Turns: []sessions.ConversationTurn{{UserText: "q", AssistantText: "a"}},
	}); err != nil {
		f.t.Fatal(err)
	}
	return m.ID
}

func (f *archFixture) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	return w
}

func (f *archFixture) json(method, path, body string, want int) map[string]any {
	f.t.Helper()
	w := f.do(method, path, body)
	if w.Code != want {
		f.t.Fatalf("%s %s: status %d (want %d): %s", method, path, w.Code, want, w.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func (f *archFixture) archivedEntry(name string) map[string]any {
	f.t.Helper()
	out := f.json("GET", "/api/archive/collections", "", 200)
	for _, e := range out["collections"].([]any) {
		if m := e.(map[string]any); m["name"] == name {
			return m
		}
	}
	return nil
}

func (f *archFixture) archiveThreeSessions() (a, b, pre string) {
	a = f.session("Projet X", 1)
	b = f.session("Projet X", 5)
	pre = f.session("Projet X", 10)
	if !f.d.Registry.SetArchived(pre, true) {
		f.t.Fatal("pre-archive failed")
	}
	out := f.json("POST", "/api/collections/Projet%20X/archive", "{}", 200)
	if out["archived_sessions"] != float64(2) {
		f.t.Fatalf("archived_sessions = %v", out["archived_sessions"])
	}
	if got := archIDs(out); len(got) != 2 || !got[a] || !got[b] {
		f.t.Fatalf("session_ids = %v", out["session_ids"])
	}
	return
}

func TestArchiveCollectionRoute(t *testing.T) {
	f := newArchFixture(t, "Projet X")
	a, b, pre := f.archiveThreeSessions()
	for _, id := range []string{a, b, pre} {
		if m, _ := f.d.Registry.Snapshot(id); !m.Archived {
			t.Fatalf("%s not archived", id)
		}
	}
	list := f.json("GET", "/api/collections", "", 200)
	if strings.Contains(archJSON(list), "Projet X") {
		t.Fatalf("tree still lists the collection: %v", list)
	}
	e := f.archivedEntry("Projet X")
	if e == nil || e["restorable"] != float64(2) || e["archived_sessions"] != float64(3) {
		t.Fatalf("archive entry = %v", e)
	}
	if w := f.do("POST", "/api/collections/General/archive", "{}"); w.Code != 400 {
		t.Fatalf("General: %d", w.Code)
	}
	if w := f.do("POST", "/api/collections/Nope/archive", "{}"); w.Code != 404 {
		t.Fatalf("unknown: %d", w.Code)
	}
}

// archIDs reads a response's session_ids as a set.
func archIDs(out map[string]any) map[string]bool {
	set := map[string]bool{}
	list, _ := out["session_ids"].([]any)
	for _, v := range list {
		if s, ok := v.(string); ok {
			set[s] = true
		}
	}
	return set
}

func archJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestArchiveCollectionRefusedWhenBusy(t *testing.T) {
	f := newArchFixture(t, "Projet X")
	a := f.session("Projet X", 1)
	f.session("Projet X", 2)
	path := filepath.Join(paths.ConfigWriteDir(), "collections.json")
	before, _ := os.ReadFile(path)
	release, ok := f.d.RunGuard.tryAcquire(a)
	if !ok {
		t.Fatal("tryAcquire")
	}
	defer release()
	out := f.json("POST", "/api/collections/Projet%20X/archive", "{}", 409)
	busy := out["busy"].([]any)
	if len(busy) != 1 || busy[0].(map[string]any)["reason"] != "turn" {
		t.Fatalf("busy = %v", busy)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatalf("collections.json changed:\n%s\n%s", before, after)
	}
	if m, _ := f.d.Registry.Snapshot(a); m.Archived {
		t.Fatal("busy session archived")
	}
}

func TestRestoreCollectionClamps(t *testing.T) {
	f := newArchFixture(t, "Projet X")
	a, b, pre := f.archiveThreeSessions()
	out := f.json("POST", "/api/archive/collections/Projet%20X/restore", `{"sessions":99}`, 200)
	if out["restored"] != float64(2) {
		t.Fatalf("restored = %v", out["restored"])
	}
	if got := archIDs(out); len(got) != 2 || !got[a] || !got[b] {
		t.Fatalf("restore session_ids = %v", out["session_ids"])
	}
	for _, id := range []string{a, b} {
		if m, _ := f.d.Registry.Snapshot(id); m.Archived {
			t.Fatalf("%s still archived", id)
		}
	}
	if m, _ := f.d.Registry.Snapshot(pre); !m.Archived {
		t.Fatal("pre-archived session was restored")
	}
	if f.archivedEntry("Projet X") != nil {
		t.Fatal("still in archive")
	}

	g := newArchFixture(t, "Projet X")
	g.archiveThreeSessions()
	if out := g.json("POST", "/api/archive/collections/Projet%20X/restore", `{"sessions":-1}`, 200); out["restored"] != float64(0) || len(archIDs(out)) != 0 {
		t.Fatalf("negative restored = %v", out)
	}
}

func TestRestoreCollectionMostRecentFirst(t *testing.T) {
	f := newArchFixture(t, "Projet X")
	newer, older, _ := f.archiveThreeSessions()
	f.json("POST", "/api/archive/collections/Projet%20X/restore", `{"sessions":1}`, 200)
	if m, _ := f.d.Registry.Snapshot(newer); m.Archived {
		t.Fatal("newer session not restored")
	}
	if m, _ := f.d.Registry.Snapshot(older); !m.Archived {
		t.Fatal("older session restored")
	}
	if w := f.do("DELETE", "/api/archive/collections/Nope", ""); w.Code != 404 {
		t.Fatalf("delete unknown: %d", w.Code)
	}
}

func TestDeleteArchivedCollectionRoute(t *testing.T) {
	f := newArchFixture(t, "Projet X")
	f.archiveThreeSessions()
	f.json("DELETE", "/api/archive/collections/Projet%20X", "", 200)
	if f.archivedEntry("Projet X") != nil {
		t.Fatal("still archived")
	}
}

func TestUnarchiveSessionCollectionActions(t *testing.T) {
	f := newArchFixture(t, "Projet X")
	a, b, _ := f.archiveThreeSessions()

	out := f.json("POST", "/api/sessions/"+a+"/unarchive", "{}", 409)
	if out["collection"] != "Projet X" || out["collection_status"] != "archived" {
		t.Fatalf("409 body = %v", out)
	}
	f.json("POST", "/api/sessions/"+a+"/unarchive", `{"collection_action":"general"}`, 200)
	if m, _ := f.d.Registry.Snapshot(a); m.Archived || m.Collection != "" {
		t.Fatalf("general: %+v", m)
	}
	f.json("POST", "/api/sessions/"+b+"/unarchive", `{"collection_action":"restore"}`, 200)
	if m, _ := f.d.Registry.Snapshot(b); m.Archived || m.Collection != "Projet X" {
		t.Fatalf("restore: %+v", m)
	}
	if st := sessions.CollectionsIn(userRoot("")).CollectionStatus("Projet X"); st != "active" {
		t.Fatalf("collection status = %s", st)
	}

	// deleted: archive again, then delete the archived collection.
	g := newArchFixture(t, "Projet X")
	c1, _, _ := g.archiveThreeSessions()
	g.json("DELETE", "/api/archive/collections/Projet%20X", "", 200)
	out = g.json("POST", "/api/sessions/"+c1+"/unarchive", "{}", 200)
	if out["moved_to_general"] != true {
		t.Fatalf("body = %v", out)
	}
	if m, _ := g.d.Registry.Snapshot(c1); m.Archived || m.Collection != "" {
		t.Fatalf("deleted: %+v", m)
	}
}

func TestArchivedListingFilterAndStatus(t *testing.T) {
	f := newArchFixture(t, "Projet X")
	f.archiveThreeSessions()
	gen := f.session("", 1)
	f.d.Registry.SetArchived(gen, true)

	out := f.json("GET", "/api/sessions?archived=true&limit=50&collection=projet%20x", "", 200)
	rows := out["sessions"].([]any)
	if len(rows) != 3 {
		t.Fatalf("rows = %d: %v", len(rows), rows)
	}
	for _, r := range rows {
		if r.(map[string]any)["collection_status"] != "archived" {
			t.Fatalf("row = %v", r)
		}
	}
	out = f.json("GET", "/api/sessions?archived=true&limit=50&collection=General", "", 200)
	rows = out["sessions"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["collection_status"] != "general" {
		t.Fatalf("General rows = %v", rows)
	}
	out = f.json("GET", "/api/archive/session-collections", "", 200)
	if s := archJSON(out); !strings.Contains(s, `"count":3`) || !strings.Contains(s, `"status":"archived"`) || !strings.Contains(s, `"status":"general"`) {
		t.Fatalf("session-collections = %s", s)
	}
}

func TestCreateArchivedNameConflict(t *testing.T) {
	f := newArchFixture(t, "Projet X", "Other")
	f.archiveThreeSessions()
	f.json("POST", "/api/collections", `{"name":"projet x"}`, 409)
	f.json("PATCH", "/api/collections/Other", `{"name":"Projet X"}`, 409)
}

func TestArchiveRoutesOwnerScoped(t *testing.T) {
	r, d, aliceSID, _ := newCookieTestEngine(t)
	if w := doWithBody(r, "ta", "POST", "/api/collections", `{"name":"Infra"}`); w.Code/100 != 2 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	m, _ := d.Registry.Get(aliceSID)
	m.Collection = "Infra"
	if err := sessions.SaveConversationFile(aliceSID, &sessions.ConversationFile{
		UserID: "alice", Collection: "Infra", Turns: []sessions.ConversationTurn{{UserText: "q", AssistantText: "a"}},
	}); err != nil {
		t.Fatal(err)
	}
	if w := doAs(r, "ta", "POST", "/api/collections/Infra/archive"); w.Code != 200 {
		t.Fatalf("archive: %d %s", w.Code, w.Body)
	}
	if w := doAs(r, "tb", "GET", "/api/archive/collections"); !strings.Contains(w.Body.String(), `"collections":[]`) {
		t.Fatalf("bob list: %s", w.Body)
	}
	if w := doAs(r, "tb", "POST", "/api/archive/collections/Infra/restore"); w.Code != http.StatusNotFound {
		t.Fatalf("bob restore: %d", w.Code)
	}
	if w := doAs(r, "tb", "DELETE", "/api/archive/collections/Infra"); w.Code != http.StatusNotFound {
		t.Fatalf("bob delete: %d", w.Code)
	}
	if w := doAs(r, "ta", "GET", "/api/archive/collections"); !strings.Contains(w.Body.String(), "Infra") {
		t.Fatalf("alice list: %s", w.Body)
	}
	time.Sleep(50 * time.Millisecond)
}
