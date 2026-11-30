package mcp

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/sandbox"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const testServerEnv = "OMNIS_MCP_TEST_SERVER"

// TestMain lets the test binary double as a tiny stdio MCP server: a test
// re-executes itself with testServerEnv set.
func TestMain(m *testing.M) {
	sandbox.MaybeRunHelper()
	if os.Getenv(testServerEnv) == "1" {
		srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
		type in struct{}
		mcp.AddTool(srv, &mcp.Tool{Name: "ping", Description: "ping"},
			func(ctx context.Context, _ *mcp.CallToolRequest, _ in) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
			})
		_ = srv.Run(context.Background(), &mcp.StdioTransport{})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testStdioServer(t *testing.T) Server {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Server{Name: "test", Command: exe, Env: map[string]string{testServerEnv: "1"}}
}

func connectAndList(t *testing.T, tr mcp.Transport) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil)
	sess, err := client.Connect(ctx, tr, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer sess.Close()
	res, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "ping" {
		t.Fatalf("tools = %+v, want [ping]", res.Tools)
	}
}

func TestStdioTransportReconnects(t *testing.T) {
	tr, err := buildTransport(testStdioServer(t))
	if err != nil {
		t.Fatal(err)
	}
	connectAndList(t, tr)
	connectAndList(t, tr)
}

func TestLazyTransportReconnects(t *testing.T) {
	lt := newLazyTransport(testStdioServer(t), nil, nil)
	connectAndList(t, lt)
	connectAndList(t, lt)
}
