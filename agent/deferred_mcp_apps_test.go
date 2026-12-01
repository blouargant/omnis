package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blouargant/omnis/core/adk"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// roCtx is a readonly context backed by a plain context.
type roCtx struct {
	adk.ReadonlyContext
	ctx context.Context
}

func (c roCtx) Deadline() (time.Time, bool) { return c.ctx.Deadline() }
func (c roCtx) Done() <-chan struct{}       { return c.ctx.Done() }
func (c roCtx) Err() error                  { return c.ctx.Err() }
func (c roCtx) Value(k any) any             { return c.ctx.Value(k) }

type noArgs struct{}

func TestAppOnlyToolsNotInDeferredBudget(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	srv := mcp.NewServer(&mcp.Implementation{Name: "apps", Version: "0"}, nil)
	ok := func(context.Context, *mcp.CallToolRequest, noArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{}, nil, nil
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "small", Description: "a model tool"}, ok)
	mcp.AddTool(srv, &mcp.Tool{Name: "app_panel", Description: strings.Repeat("app only words ", 4000),
		Meta: mcp.Meta{"ui": map[string]any{"resourceUri": "ui://apps/p", "visibility": []any{"app"}}}}, ok)
	hs := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	defer hs.Close()

	pool := mcpcfg.NewPool(nil)
	h, err := pool.Acquire(mcpcfg.Server{Name: "apps", Type: "http", URL: hs.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cached.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	g := newMCPDeferral(1000)
	ts := g.add("apps", nil, h.Cached)
	tools, err := ts.Tools(roCtx{ctx: ctx})
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools {
		if tl.Name() == "app_panel" {
			t.Fatal("app-only tool mounted on the agent")
		}
	}
	if n := h.Cached.EstimatedTokens(); n <= 0 || n > 1000 {
		t.Fatalf("estimated tokens = %d, want only the model tool counted", n)
	}
	if g.isDeferred("apps") {
		t.Fatal("server deferred because of its app-only tool")
	}
}
