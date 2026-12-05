package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/sessions"
	"github.com/gin-gonic/gin"
)

func iconEngine(t *testing.T) *gin.Engine {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
	if _, _, err := sessions.AddCollection("Veille"); err != nil {
		t.Fatal(err)
	}
	return newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background()})
}

func iconCall(t *testing.T, e *gin.Engine, method, path, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	e.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func listedIcon(t *testing.T, e *gin.Engine, name string) (string, bool) {
	t.Helper()
	_, out := iconCall(t, e, http.MethodGet, "/api/collections", "")
	for _, row := range out["collections"].([]any) {
		m := row.(map[string]any)
		if m["name"] == name {
			ic, ok := m["icon"].(string)
			return ic, ok
		}
	}
	t.Fatalf("collection %q not listed", name)
	return "", false
}

func withIconKeywords(t *testing.T, kw []string, err error) {
	t.Helper()
	prev := iconKeywords
	iconKeywords = func(serverDeps, context.Context, agent.IconInput) ([]string, error) { return kw, err }
	t.Cleanup(func() { iconKeywords = prev })
}

func TestCollectionIconPatchAndList(t *testing.T) {
	e := iconEngine(t)
	if code, _ := iconCall(t, e, http.MethodPatch, "/api/collections/Veille", `{"icon":"leaf"}`); code != http.StatusOK {
		t.Fatalf("PATCH status %d", code)
	}
	if ic, _ := listedIcon(t, e, "Veille"); ic != "leaf" {
		t.Fatalf("icon = %q", ic)
	}
	if code, _ := iconCall(t, e, http.MethodPatch, "/api/collections/Veille", `{"icon":"nope-xyz"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown icon status %d", code)
	}
	iconCall(t, e, http.MethodPatch, "/api/collections/Veille", `{"icon":""}`)
	if _, ok := listedIcon(t, e, "Veille"); ok {
		t.Fatal("icon not cleared")
	}
}

func TestCollectionIconCreate(t *testing.T) {
	e := iconEngine(t)
	if code, _ := iconCall(t, e, http.MethodPost, "/api/collections", `{"name":"Cars","icon":"car"}`); code != http.StatusCreated {
		t.Fatalf("POST status %d", code)
	}
	if ic, _ := listedIcon(t, e, "Cars"); ic != "car" {
		t.Fatalf("icon = %q", ic)
	}
	if code, _ := iconCall(t, e, http.MethodPost, "/api/collections", `{"name":"Bad","icon":"nope-xyz"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown icon status %d", code)
	}
}

func TestStaleIconReadsAsNone(t *testing.T) {
	e := iconEngine(t)
	if err := sessions.SetCollectionIcon("Veille", "not-an-icon"); err != nil {
		t.Fatal(err)
	}
	if _, ok := listedIcon(t, e, "Veille"); ok {
		t.Fatal("stale icon listed")
	}
	_, ctx := iconCall(t, e, http.MethodGet, "/api/collections/Veille/context", "")
	if _, ok := ctx["icon"]; ok && ctx["icon"] != "" {
		t.Fatalf("stale icon in context GET: %v", ctx["icon"])
	}
	icons, _ := sessions.CollectionIcons()
	if icons["Veille"] != "not-an-icon" {
		t.Fatal("stored value must be kept")
	}
}

func iconList(out map[string]any) []string {
	var got []string
	for _, v := range out["icons"].([]any) {
		got = append(got, v.(string))
	}
	return got
}

func TestIconSuggestions(t *testing.T) {
	e := iconEngine(t)
	withIconKeywords(t, []string{"leaf", "tree"}, nil)
	code, out := iconCall(t, e, http.MethodPost, "/api/collections/Veille/icon-suggestions", "")
	got := iconList(out)
	if code != http.StatusOK || len(got) == 0 || got[0] != "leaf" || len(got) > 8 {
		t.Fatalf("status %d icons %v", code, got)
	}
	// Not created yet: the name comes from the body.
	if code, out := iconCall(t, e, http.MethodPost, "/api/collections/_new/icon-suggestions", `{"name":"Garden"}`); code != http.StatusOK || len(iconList(out)) == 0 {
		t.Fatalf("_new status %d %v", code, out)
	}
	withIconKeywords(t, nil, errors.New("model down"))
	code, out = iconCall(t, e, http.MethodPost, "/api/collections/Veille/icon-suggestions", "")
	if code != http.StatusOK || len(iconList(out)) != 0 {
		t.Fatalf("failure: status %d %v", code, out)
	}
}

func TestIconSuggestionsGeneral(t *testing.T) {
	e := iconEngine(t)
	withIconKeywords(t, []string{"leaf"}, nil)
	if code, _ := iconCall(t, e, http.MethodPost, "/api/collections/General/icon-suggestions", ""); code != http.StatusBadRequest {
		t.Fatalf("General status %d", code)
	}
}

func TestIconSearch(t *testing.T) {
	e := iconEngine(t)
	withIconKeywords(t, []string{"car"}, nil)
	code, out := iconCall(t, e, http.MethodPost, "/api/icon-search", `{"query":"voiture"}`)
	got := iconList(out)
	if code != http.StatusOK || !slices.Contains(got, "car") || len(got) > 24 {
		t.Fatalf("status %d icons %v", code, got)
	}
	if code, _ := iconCall(t, e, http.MethodPost, "/api/icon-search", `{"query":"  "}`); code != http.StatusBadRequest {
		t.Fatalf("empty query status %d", code)
	}
}
