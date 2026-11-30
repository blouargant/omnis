package mcp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/internal/paths"
)

// ctxOnly is a tool/readonly context backed by a plain context; any other
// method panics (the toolset only uses it as a context.Context).
type ctxOnly struct {
	adk.ToolContext
	ctx    context.Context
	sid    string
	callID string
}

func (c ctxOnly) SessionID() string      { return c.sid }
func (c ctxOnly) FunctionCallID() string { return c.callID }

func (c ctxOnly) Deadline() (time.Time, bool) { return c.ctx.Deadline() }
func (c ctxOnly) Done() <-chan struct{}       { return c.ctx.Done() }
func (c ctxOnly) Err() error                  { return c.ctx.Err() }
func (c ctxOnly) Value(k any) any             { return c.ctx.Value(k) }

func testCtx(t *testing.T) ctxOnly {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	t.Setenv("OMNIS_HOME", t.TempDir())
	return ctxOnly{ctx: ctx, sid: "sess-1", callID: "call-1"}
}

// memTransport connects to srv over a fresh in-memory pair on every Connect,
// keeping the server sessions so a test can kill them.
type memTransport struct {
	srv *mcp.Server

	mu       sync.Mutex
	sessions []*mcp.ServerSession
	connects int
}

func (m *memTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	ct, st := mcp.NewInMemoryTransports()
	ss, err := m.srv.Connect(ctx, st, nil)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.sessions = append(m.sessions, ss)
	m.connects++
	m.mu.Unlock()
	return ct.Connect(ctx)
}

func (m *memTransport) killServerSide() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		_ = s.Close()
	}
	m.sessions = nil
}

type emptyIn struct{}

func newTestServer(opts *mcp.ServerOptions) *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, opts)
}

func addTextTool(srv *mcp.Server, name, text string) {
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: "says " + text},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		})
}

func toolsetFor(t *testing.T, srv *mcp.Server) (*serverToolset, *memTransport) {
	t.Helper()
	tr := &memTransport{srv: srv}
	ts := newServerToolset("srv", nil, tr)
	t.Cleanup(func() { _ = ts.Close() })
	return ts, tr
}

func findTool(t *testing.T, tools []tool.Tool, name string) *mcpTool {
	t.Helper()
	for _, tl := range tools {
		if tl.Name() == name {
			mt, ok := tl.(*mcpTool)
			if !ok {
				t.Fatalf("%s is %T, want *mcpTool", name, tl)
			}
			return mt
		}
	}
	t.Fatalf("tool %q not listed", name)
	return nil
}

func TestToolsetListsWithPagination(t *testing.T) {
	srv := newTestServer(&mcp.ServerOptions{PageSize: 2})
	for i := range 5 {
		addTextTool(srv, fmt.Sprintf("t%d", i), "x")
	}
	ts, tr := toolsetFor(t, srv)
	if tr.connects != 0 {
		t.Fatal("connected before first use")
	}
	tools, err := ts.Tools(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 5 {
		t.Fatalf("listed %d tools, want 5", len(tools))
	}
	if tr.connects != 1 {
		t.Fatalf("connects = %d, want 1", tr.connects)
	}
}

func TestToolDeclarationSchemas(t *testing.T) {
	srv := newTestServer(nil)
	type in struct {
		Q string `json:"q"`
	}
	type out struct {
		N int `json:"n"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "search", Description: "Search things"},
		func(context.Context, *mcp.CallToolRequest, in) (*mcp.CallToolResult, out, error) {
			return nil, out{N: 1}, nil
		})
	ts, _ := toolsetFor(t, srv)
	tools, err := ts.Tools(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	mt := findTool(t, tools, "search")
	d := mt.Declaration()
	if d.Name != "search" || d.Description != "Search things" || mt.Description() != "Search things" {
		t.Fatalf("declaration = %+v", d)
	}
	if d.ParametersJsonSchema == nil || !strings.Contains(fmt.Sprint(d.ParametersJsonSchema), "q") {
		t.Fatalf("parameters schema = %v", d.ParametersJsonSchema)
	}
	if d.ResponseJsonSchema == nil || !strings.Contains(fmt.Sprint(d.ResponseJsonSchema), "n") {
		t.Fatalf("response schema = %v", d.ResponseJsonSchema)
	}
	if mt.IsLongRunning() {
		t.Fatal("IsLongRunning = true")
	}
	req := &model.LLMRequest{}
	if err := mt.ProcessRequest(nil, req); err != nil {
		t.Fatal(err)
	}
	if req.Tools["search"] != mt {
		t.Fatal("ProcessRequest did not pack the tool itself")
	}
}

func TestRunTextAndStructured(t *testing.T) {
	srv := newTestServer(nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "blocks"},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.TextContent{Text: "hello "},
				&mcp.TextContent{Text: "world"},
				&mcp.ImageContent{MIMEType: "image/png", Data: make([]byte, 182*1024)},
				&mcp.AudioContent{MIMEType: "audio/wav", Data: make([]byte, 10)},
				&mcp.ImageContent{MIMEType: "image/jpeg", Data: make([]byte, 1536*1024)},
				&mcp.ResourceLink{URI: "file:///a.txt", Name: "a"},
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///b.txt", MIMEType: "text/plain", Text: "body"}},
			}}, nil, nil
		})
	type out struct {
		N int `json:"n"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "structured"},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, out, error) {
			return nil, out{N: 7}, nil
		})
	ts, _ := toolsetFor(t, srv)
	ctx := testCtx(t)
	tools, err := ts.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}

	res, err := findTool(t, tools, "blocks").Run(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(paths.UploadsDir(), "sess-1", "mcp-media")
	want := strings.Join([]string{
		"hello world",
		"[image 1: image/png, 182 KB, saved to " + filepath.Join(dir, "call-1-image-1.png") + "]",
		"[audio 1: audio/wav, 10 bytes, saved to " + filepath.Join(dir, "call-1-audio-1.wav") + "]",
		"[image 2: image/jpeg, 1.5 MB, saved to " + filepath.Join(dir, "call-1-image-2.jpg") + "]",
		`[MCP resource link: uri="file:///a.txt", name="a"]`,
		`[MCP embedded resource: uri="file:///b.txt", mimeType="text/plain"]`,
		"body",
	}, "\n")
	if res["output"] != want {
		t.Fatalf("output =\n%q\nwant\n%q", res["output"], want)
	}

	res, err = findTool(t, tools, "structured").Run(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := res["output"].(map[string]any)
	if !ok || fmt.Sprint(m["n"]) != "7" {
		t.Fatalf("structured output = %#v", res["output"])
	}
}

func TestRunIsErrorReturnsError(t *testing.T) {
	srv := newTestServer(nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "fail"},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "bad input"}}}, nil, nil
		})
	ts, _ := toolsetFor(t, srv)
	ctx := testCtx(t)
	tools, err := ts.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = findTool(t, tools, "fail").Run(ctx, map[string]any{})
	if err == nil || err.Error() != "Tool execution failed. Details: bad input" {
		t.Fatalf("err = %v", err)
	}
}

func TestRunReconnectsOnce(t *testing.T) {
	srv := newTestServer(nil)
	addTextTool(srv, "ping", "pong")
	ts, tr := toolsetFor(t, srv)
	ctx := testCtx(t)
	tools, err := ts.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ping := findTool(t, tools, "ping")
	if res, err := ping.Run(ctx, map[string]any{}); err != nil || res["output"] != "pong" {
		t.Fatalf("first call: %v %v", res, err)
	}

	tr.killServerSide()
	if res, err := ping.Run(ctx, map[string]any{}); err != nil || res["output"] != "pong" {
		t.Fatalf("call after the server closed: %v %v", res, err)
	}
	if tr.connects != 2 {
		t.Fatalf("connects = %d, want 2", tr.connects)
	}

	// An error that is not a closed connection is returned as is, no reconnect.
	_, err = findTool(t, tools, "ping").set.callTool(ctx, &mcp.CallToolParams{Name: "nope", Arguments: map[string]any{}})
	if err == nil || shouldRefreshConnection(err) {
		t.Fatalf("unknown tool err = %v", err)
	}
	if tr.connects != 2 {
		t.Fatalf("connects after a plain error = %d, want 2", tr.connects)
	}
}

func TestShouldRefreshConnection(t *testing.T) {
	for _, err := range []error{
		mcp.ErrConnectionClosed,
		fmt.Errorf("wrapped: %w", mcp.ErrConnectionClosed),
		&jsonrpc.Error{Code: -32004, Message: "connection is closing"},
		fmt.Errorf("call: %w", &jsonrpc.Error{Code: -32004, Message: "connection is closing"}),
	} {
		if !shouldRefreshConnection(err) {
			t.Errorf("%v: want refresh", err)
		}
	}
	for _, err := range []error{
		errors.New("invalid params"),
		errors.New("upstream database connection closed"),
		&jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "connection is closing"},
	} {
		if shouldRefreshConnection(err) {
			t.Errorf("%v: want no refresh", err)
		}
	}
}

func TestToolAnnotationsExposed(t *testing.T) {
	srv := newTestServer(nil)
	no := false
	mcp.AddTool(srv, &mcp.Tool{Name: "read", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no}},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	addTextTool(srv, "plain", "x")
	ts, _ := toolsetFor(t, srv)
	tools, err := ts.Tools(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	var at AnnotatedTool = findTool(t, tools, "read")
	a := at.MCPAnnotations()
	if a == nil || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
		t.Fatalf("annotations = %+v", a)
	}
	if a := findTool(t, tools, "plain").MCPAnnotations(); a != nil && (a.ReadOnlyHint || a.DestructiveHint != nil) {
		t.Fatalf("plain annotations = %+v", a)
	}
}

func TestToolsetClose(t *testing.T) {
	srv := newTestServer(nil)
	addTextTool(srv, "ping", "pong")
	ts, _ := toolsetFor(t, srv)
	ctx := testCtx(t)
	if _, err := ts.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ts.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Tools(ctx); !errors.Is(err, mcp.ErrConnectionClosed) {
		t.Fatalf("after Close: %v", err)
	}
}

// A server error that merely mentions a closed connection must not make a
// call run twice on a healthy session.
func TestRunServerErrorMentioningClosedConnectionRunsOnce(t *testing.T) {
	srv := newTestServer(nil)
	var calls atomic.Int32
	mcp.AddTool(srv, &mcp.Tool{Name: "write"},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			calls.Add(1)
			return nil, nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "upstream database connection closed"}
		})
	ts, tr := toolsetFor(t, srv)
	ctx := testCtx(t)
	tools, err := ts.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = findTool(t, tools, "write").Run(ctx, map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "upstream database connection closed") {
		t.Fatalf("err = %v", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("tool ran %d times, want 1", n)
	}
	if tr.connects != 1 {
		t.Fatalf("connects = %d, want 1", tr.connects)
	}
}

// A refresh on a session that still answers a ping does not retry: the
// failure came from the call, not the connection. (Pinned to a protocol
// version where Ping is a real round trip; on 2026-07-28 go-sdk refuses
// Ping locally and the session is always replaced.)
func TestRetryNeedsANewSession(t *testing.T) {
	srv := newTestServer(nil)
	ts, tr := toolsetFor(t, srv)
	ts.sessionOpts = &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"}
	ctx := testCtx(t)
	runs := 0
	_, _, err := withRetry(ctx, ts, func(*mcp.ClientSession) (int, error) {
		runs++
		return 0, mcp.ErrConnectionClosed
	})
	if !errors.Is(err, mcp.ErrConnectionClosed) || runs != 1 || tr.connects != 1 {
		t.Fatalf("err=%v runs=%d connects=%d, want closed/1/1", err, runs, tr.connects)
	}
}
