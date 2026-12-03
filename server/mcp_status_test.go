package main

import (
	"encoding/json"
	"net/http"
	"testing"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

func TestMCPStatusViewDefaultsToIdle(t *testing.T) {
	got := mcpStatusView([]string{"fs", "jira"}, map[string]mcpcfg.ServerStatus{
		"fs": {State: mcpcfg.StateError, Err: "boom"},
	}, nil)
	if len(got) != 2 || got[0].Name != "fs" || got[0].State != "error" || got[0].Error != "boom" {
		t.Fatalf("got %+v", got)
	}
	if got[1].Name != "jira" || got[1].State != "idle" {
		t.Fatalf("a server the pool never built must read idle, got %+v", got[1])
	}
}

func TestMCPStatusListsConfiguredServers(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"b":{"command":"true"},"a":{"url":"https://example.invalid/mcp"}}}`)
	r, _ := newOAuthTestEngine(t, nil)
	w := serve(r, bearer("GET", "/api/mcp/status", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Servers []mcpServerView `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Servers) != 2 || body.Servers[0].Name != "a" || body.Servers[1].Name != "b" {
		t.Fatalf("servers = %+v, want [a b] sorted", body.Servers)
	}
	for _, s := range body.Servers {
		if s.State != "idle" {
			t.Fatalf("server %s state = %q, want idle (never connected)", s.Name, s.State)
		}
	}
}
