package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// skillsServer is a fake HTTP MCP endpoint answering skills/list and
// resources/read through handler.
type skillsServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []recordedReq
}

func newSkillsServer(t *testing.T, handler func(method string, params map[string]any) (status int, result string, rpcCode int)) *skillsServer {
	t.Helper()
	s := &skillsServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.reqs = append(s.reqs, recordedReq{header: r.Header.Clone(), body: body})
		s.mu.Unlock()
		params, _ := body["params"].(map[string]any)
		method, _ := body["method"].(string)
		status, result, code := handler(method, params)
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		id, _ := json.Marshal(body["id"])
		w.Header().Set("Content-Type", "application/json")
		if code != 0 {
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(id)+`,"error":{"code":`+itoa(code)+`,"message":"nope"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(id)+`,"result":`+result+`}`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func skillsPool(t *testing.T, s *skillsServer) *Pool {
	t.Helper()
	pool := NewPool(nil)
	h, err := pool.Acquire(Server{Name: "sk", Type: "http", URL: s.srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	return pool
}

func TestListSkillsFollowsCursor(t *testing.T) {
	s := newSkillsServer(t, func(method string, params map[string]any) (int, string, int) {
		if params["cursor"] == "p2" {
			return 0, `{"resultType":"complete","skills":[{"uri":"skill://b/SKILL.md","frontmatter":{"name":"b"},"resources":[]}]}`, 0
		}
		return 0, `{"skills":[{"uri":"skill://a/SKILL.md","frontmatter":{"name":"a","description":"d"},"resources":[{"uri":"skill://a/SKILL.md","digest":"sha256:abc","size":3}]}],"nextCursor":"p2"}`, 0
	})
	got, err := skillsPool(t, s).ListSkills(evCtx(t), "sk", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].URI != "skill://a/SKILL.md" || got[1].URI != "skill://b/SKILL.md" {
		t.Fatalf("skills = %+v", got)
	}
	if got[0].Frontmatter["name"] != "a" || len(got[0].Resources) != 1 || got[0].Resources[0].Digest != "sha256:abc" || got[0].Resources[0].Size != 3 {
		t.Fatalf("first skill = %+v", got[0])
	}
	for _, r := range s.reqs {
		if r.header.Get("Mcp-Method") != "skills/list" {
			t.Fatalf("Mcp-Method = %q", r.header.Get("Mcp-Method"))
		}
	}
	if len(s.reqs) != 2 {
		t.Fatalf("%d requests", len(s.reqs))
	}
}

func TestListSkillsDynamic(t *testing.T) {
	s := newSkillsServer(t, func(string, map[string]any) (int, string, int) {
		return 0, `{"resultType":"complete","skills":[{"uri":"skill://d/SKILL.md","frontmatter":{},"resources":"dynamic"}]}`, 0
	})
	got, err := skillsPool(t, s).ListSkills(evCtx(t), "sk", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Dynamic || got[0].Resources != nil {
		t.Fatalf("skills = %+v", got)
	}
}

func TestReadSkillFileTextAndBlob(t *testing.T) {
	s := newSkillsServer(t, func(method string, params map[string]any) (int, string, int) {
		if method != "resources/read" {
			return 0, `{}`, rpcMethodNotFound
		}
		switch params["uri"] {
		case "skill://a/SKILL.md":
			return 0, `{"contents":[{"uri":"skill://a/SKILL.md","mimeType":"text/markdown","text":"héllo"}]}`, 0
		case "skill://a/bin":
			return 0, `{"contents":[{"uri":"skill://a/bin","blob":"` + base64.StdEncoding.EncodeToString([]byte{0, 1, 2, 255}) + `"}]}`, 0
		}
		return 0, `{"contents":[]}`, 0
	})
	pool := skillsPool(t, s)
	b, err := pool.ReadSkillFile(evCtx(t), "sk", "", "skill://a/SKILL.md")
	if err != nil || string(b) != "héllo" {
		t.Fatalf("text: %q %v", b, err)
	}
	b, err = pool.ReadSkillFile(evCtx(t), "sk", "", "skill://a/bin")
	if err != nil || !bytes.Equal(b, []byte{0, 1, 2, 255}) {
		t.Fatalf("blob: %v %v", b, err)
	}
	if _, err := pool.ReadSkillFile(evCtx(t), "sk", "", "skill://a/none"); err == nil {
		t.Fatal("empty contents should error")
	}
}

func TestSkillsErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   int
		want   error
	}{
		{"unsupported", 0, -32601, ErrSkillsUnsupported},
		{"401", 401, 0, ErrNeedsSignIn},
		{"forbidden", 0, -32024, ErrNeedsSignIn},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSkillsServer(t, func(string, map[string]any) (int, string, int) { return c.status, "", c.code })
			pool := skillsPool(t, s)
			if _, err := pool.ListSkills(evCtx(t), "sk", ""); !errors.Is(err, c.want) {
				t.Fatalf("list: %v, want %v", err, c.want)
			}
			if _, err := pool.ReadSkillFile(evCtx(t), "sk", "", "skill://a/SKILL.md"); !errors.Is(err, c.want) {
				t.Fatalf("read: %v, want %v", err, c.want)
			}
		})
	}
}

func TestReadSkillFileLargeResponse(t *testing.T) {
	mk := func(n int) func(string, map[string]any) (int, string, int) {
		return func(string, map[string]any) (int, string, int) {
			return 0, `{"contents":[{"uri":"u","blob":"` + base64.StdEncoding.EncodeToString(make([]byte, n)) + `"}]}`, 0
		}
	}
	s := newSkillsServer(t, mk(12<<20))
	b, err := skillsPool(t, s).ReadSkillFile(evCtx(t), "sk", "", "u")
	if err != nil || len(b) != 12<<20 {
		t.Fatalf("12 MiB: %d %v", len(b), err)
	}
	s2 := newSkillsServer(t, mk(17<<20))
	_, err = skillsPool(t, s2).ReadSkillFile(evCtx(t), "sk", "", "u")
	if err == nil || !strings.Contains(err.Error(), "response too large") {
		t.Fatalf("17 MiB: %v", err)
	}
}

func TestConfiguredHTTPServers(t *testing.T) {
	f := false
	tr := true
	c := &Config{Servers: map[string]Server{
		"zeta":  {Name: "zeta", Type: "http", URL: "https://z"},
		"alpha": {Name: "alpha", Type: "http", URL: "https://a", Skills: &tr},
		"off":   {Name: "off", Type: "http", URL: "https://o", Skills: &f},
		"local": {Name: "local", Command: "x"},
	}}
	got := ConfiguredHTTPServers(c)
	if len(got) != 2 || got[0].Name != "alpha" || got[1].Name != "zeta" {
		t.Fatalf("got %+v", got)
	}
	if ConfiguredHTTPServers(nil) != nil {
		t.Fatal("nil config")
	}
}

// A listing that still has a cursor after the page cap is partial: it must be
// an error, or a caller would prune skills that were merely not listed.
func TestListSkillsPageCapIsAnError(t *testing.T) {
	n := 0
	s := newSkillsServer(t, func(method string, params map[string]any) (int, string, int) {
		n++
		return 0, `{"skills":[{"uri":"skill://a` + itoa(n) + `/SKILL.md","frontmatter":{},"resources":[]}],"nextCursor":"c` + itoa(n) + `"}`, 0
	})
	got, err := skillsPool(t, s).ListSkills(evCtx(t), "sk", "")
	if err == nil {
		t.Fatalf("no error, %d skills", len(got))
	}
	if got != nil {
		t.Fatalf("partial result returned: %d skills", len(got))
	}
}

// A server repeating its cursor would loop: also a partial listing.
func TestListSkillsRepeatedCursorIsAnError(t *testing.T) {
	s := newSkillsServer(t, func(method string, params map[string]any) (int, string, int) {
		return 0, `{"skills":[],"nextCursor":"same"}`, 0
	})
	if _, err := skillsPool(t, s).ListSkills(evCtx(t), "sk", ""); err == nil {
		t.Fatal("no error")
	}
}

// resources/read must carry Mcp-Name = the resource URI (2026-07-28 standard
// headers; go-sdk servers answer -32020 "missing required Mcp-Name header"
// otherwise), Base64-wrapped when not header-safe.
func TestReadSkillFileSendsMcpName(t *testing.T) {
	s := newSkillsServer(t, func(method string, params map[string]any) (int, string, int) {
		return 0, `{"contents":[{"uri":"x","text":"ok"}]}`, 0
	})
	pool := skillsPool(t, s)
	for _, uri := range []string{"skill://iaparc/SKILL.md", "skill://é/SKILL.md"} {
		if _, err := pool.ReadSkillFile(evCtx(t), "sk", "", uri); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reqs) != 2 {
		t.Fatalf("requests = %d", len(s.reqs))
	}
	if got := s.reqs[0].header.Values("Mcp-Name"); len(got) != 1 || got[0] != "skill://iaparc/SKILL.md" {
		t.Errorf("Mcp-Name = %q", got)
	}
	want := "=?base64?" + base64.StdEncoding.EncodeToString([]byte("skill://é/SKILL.md")) + "?="
	if got := s.reqs[1].header.Get("Mcp-Name"); got != want {
		t.Errorf("non-ASCII Mcp-Name = %q, want %q", got, want)
	}
}
