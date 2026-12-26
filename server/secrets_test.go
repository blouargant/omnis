package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/scheduler"
	"github.com/blouargant/omnis/internal/secrets"
	"github.com/blouargant/omnis/internal/sessions"
)

func TestSecretsRoutes(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	const pass, value = "a long passphrase", "never-shown-value"
	store := secrets.NewStore()
	engine := newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background(), Secrets: store})
	do := func(method, path, body string, want int) string {
		t.Helper()
		w := memReq(t, engine, method, "/api/secrets"+path, body)
		if w.Code != want {
			t.Fatalf("%s %s = %d: %s", method, path, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), value) {
			t.Fatalf("%s %s returned the password", method, path)
		}
		return w.Body.String()
	}
	if b := do(http.MethodGet, "", "", 200); !strings.Contains(b, `"exists":false`) {
		t.Fatal(b)
	}
	v := store.In(paths.ConfigWriteDir())
	if err := v.Create(pass); err != nil {
		t.Fatal(err)
	}
	if err := v.Put("nas", value, secrets.Use{ID: "u1", Command: "ssh nas uptime", Dir: "/"}); err != nil {
		t.Fatal(err)
	}
	if b := do(http.MethodGet, "", "", 200); !strings.Contains(b, "ssh nas uptime") {
		t.Fatal(b)
	}
	if b := do(http.MethodPost, "/lock", "", 200); strings.Contains(b, "ssh nas") || !strings.Contains(b, `"name":"nas"`) {
		t.Fatal(b)
	}
	do(http.MethodDelete, "/nas/uses/u1", "", http.StatusConflict)
	v.Need("nas") // a scheduled run is waiting
	if b := do(http.MethodGet, "", "", 200); !strings.Contains(b, `"needed":["nas"]`) {
		t.Fatal(b)
	}
	do(http.MethodPost, "/unlock", `{"passphrase":"wrong"}`, http.StatusForbidden)
	do(http.MethodPost, "/unlock", `{"passphrase":"`+pass+`"}`, 200)
	if b := do(http.MethodGet, "", "", 200); !strings.Contains(b, `"needed":[]`) {
		t.Fatal(b)
	}
	if b := do(http.MethodDelete, "/nas/uses/u1", "", 200); strings.Contains(b, "ssh nas") {
		t.Fatal(b)
	}
	do(http.MethodDelete, "/nas", "", 200)
	do(http.MethodDelete, "/nas", "", 404)
}

func TestScheduledTasksNeedingTheVault(t *testing.T) {
	saved := []string{"nas-backup", "db"}
	ran := time.Now()
	for _, c := range []struct {
		name string
		job  scheduler.Job
		want []string
	}{
		{"used before", scheduler.Job{Enabled: true, Prompt: "back up", Secrets: []string{"nas-backup"}, LastRun: ran}, []string{"nas-backup"}},
		{"never ran, named", scheduler.Job{Enabled: true, Prompt: "Copy photos with `NAS-backup`."}, []string{"nas-backup"}},
		{"never ran, part of a word", scheduler.Job{Enabled: true, Prompt: "clean the dbus logs"}, nil},
		{"ran without it", scheduler.Job{Enabled: true, Prompt: "check the db", LastRun: ran, Runs: 1}, nil},
		{"deleted password", scheduler.Job{Enabled: true, Secrets: []string{"gone"}, LastRun: ran}, nil},
		{"disabled", scheduler.Job{Secrets: []string{"db"}}, nil},
	} {
		got := appendScheduledSecret(nil, c.job, saved)
		if len(c.want) == 0 && len(got) == 0 {
			continue
		}
		if len(got) != 1 || !slices.Equal(got[0].Secrets, c.want) {
			t.Errorf("%s: %+v, want %v", c.name, got, c.want)
		}
	}
}
