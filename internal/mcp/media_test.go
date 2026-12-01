package mcp

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/toolmedia"
	"github.com/blouargant/omnis/internal/paths"
)

func runMediaTool(t *testing.T, ctx ctxOnly, content []mcp.Content, structured any) map[string]any {
	t.Helper()
	srv := newTestServer(nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "m"},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: content, StructuredContent: structured}, nil, nil
		})
	ts, _ := toolsetFor(t, srv)
	tools, err := ts.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := findTool(t, tools, "m").Run(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunStoresImageAndReturnsRef(t *testing.T) {
	ctx := testCtx(t)
	data := []byte("\x89PNGdata")
	res := runMediaTool(t, ctx, []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: data}}, nil)
	path := filepath.Join(paths.UploadsDir(), "sess-1", "mcp-media", "call-1-image-1.png")
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("file: %v %q", err, got)
	}
	refs := toolmedia.Refs(res)
	want := toolmedia.MediaRef{Kind: "image", MIME: "image/png", File: "call-1-image-1.png", Path: path, Bytes: int64(len(data)), Index: 1}
	if len(refs) != 1 || refs[0] != want {
		t.Fatalf("refs = %+v", refs)
	}
	if res["output"] != "[image 1: image/png, 8 bytes, saved to "+path+"]" {
		t.Fatalf("output = %q", res["output"])
	}
}

func TestRunUsesRootSession(t *testing.T) {
	ctx := testCtx(t)
	ctx.ctx = events.WithRootSession(ctx.ctx, "root-9")
	res := runMediaTool(t, ctx, []mcp.Content{&mcp.ImageContent{MIMEType: "image/gif", Data: []byte("g")}}, nil)
	if p := toolmedia.Refs(res)[0].Path; !strings.Contains(p, filepath.Join("root-9", "mcp-media")) {
		t.Fatalf("path = %s", p)
	}
}

func TestRunAudioRef(t *testing.T) {
	res := runMediaTool(t, testCtx(t), []mcp.Content{&mcp.AudioContent{MIMEType: "audio/mpeg", Data: []byte("abc")}}, nil)
	refs := toolmedia.Refs(res)
	if len(refs) != 1 || refs[0].Kind != "audio" || refs[0].File != "call-1-audio-1.mp3" {
		t.Fatalf("refs = %+v", refs)
	}
	if !strings.HasPrefix(res["output"].(string), "[audio 1: audio/mpeg, 3 bytes, saved to ") {
		t.Fatalf("output = %q", res["output"])
	}
}

func TestRunEmbeddedImageBlob(t *testing.T) {
	res := runMediaTool(t, testCtx(t), []mcp.Content{&mcp.EmbeddedResource{
		Resource: &mcp.ResourceContents{URI: "file:///a.webp", MIMEType: "image/webp", Blob: []byte("w")}}}, nil)
	refs := toolmedia.Refs(res)
	if len(refs) != 1 || refs[0].Kind != "image" || refs[0].File != "call-1-image-1.webp" {
		t.Fatalf("refs = %+v", refs)
	}
	// A non-media blob keeps today's text.
	res = runMediaTool(t, testCtx(t), []mcp.Content{&mcp.EmbeddedResource{
		Resource: &mcp.ResourceContents{URI: "file:///a.zip", MIMEType: "application/zip", Blob: []byte("z")}}}, nil)
	if toolmedia.Refs(res) != nil || !strings.Contains(res["output"].(string), "size=1 bytes") {
		t.Fatalf("res = %+v", res)
	}
}

// The in-process transport caps a frame below the media cap, so the cap is
// exercised on the renderer Run uses.
func TestRunOverCapNotStored(t *testing.T) {
	testCtx(t) // sets OMNIS_HOME
	store := newMediaStore("sess-1", "call-1")
	out := formatMCPContent([]mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: make([]byte, MaxMediaBytes+1)}}, store)
	if len(store.refs) != 0 {
		t.Fatal("over-cap media must have no ref")
	}
	if out != "[image 1: not kept, 20.0 MB > 20 MB]" {
		t.Fatalf("output = %q", out)
	}
	if _, err := os.Stat(store.dir); err == nil {
		t.Fatal("directory created for nothing")
	}
}

func TestRunKeepsMediaWithStructuredContent(t *testing.T) {
	res := runMediaTool(t, testCtx(t), []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: []byte("p")}},
		map[string]any{"n": 1})
	if len(toolmedia.Refs(res)) != 1 {
		t.Fatalf("media lost: %+v", res)
	}
	if _, ok := res["output"].(map[string]any); !ok {
		t.Fatalf("output = %#v", res["output"])
	}
}

func TestMediaFileNameSanitised(t *testing.T) {
	ctx := testCtx(t)
	ctx.callID = "a/../b"
	res := runMediaTool(t, ctx, []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: []byte("p")}}, nil)
	ref := toolmedia.Refs(res)[0]
	if strings.ContainsAny(ref.File, `/\`) || filepath.Dir(ref.Path) != filepath.Join(paths.UploadsDir(), "sess-1", "mcp-media") {
		t.Fatalf("ref = %+v", ref)
	}
}

func TestMediaNamesDoNotCollide(t *testing.T) {
	ctx := testCtx(t)
	res := runMediaTool(t, ctx, []mcp.Content{
		&mcp.ImageContent{MIMEType: "image/x-foo", Data: []byte("i")},
		&mcp.AudioContent{MIMEType: "audio/x-foo", Data: []byte("a")},
	}, nil)
	refs := toolmedia.Refs(res)
	if len(refs) != 2 || refs[0].Path == refs[1].Path {
		t.Fatalf("refs = %+v", refs)
	}
	if b, _ := os.ReadFile(refs[0].Path); string(b) != "i" {
		t.Fatalf("first overwritten: %q", b)
	}
}

func TestSanitiseInjectiveAndEmptyIDs(t *testing.T) {
	testCtx(t)
	if sanitiseName("a/b") == sanitiseName("a_b") {
		t.Fatal("a/b and a_b collide")
	}
	if MediaDir("a/b") == MediaDir("a_b") || MediaDir("") == MediaDir("_unattributed") {
		t.Fatal("session dirs collide")
	}
	if got, want := MediaDir("teaching-kite"), filepath.Join(paths.UploadsDir(), "teaching-kite", "mcp-media"); got != want {
		t.Fatalf("MediaDir = %s", got)
	}
	c1, c2 := testCtx(t), testCtx(t)
	c1.callID, c2.callID = "", ""
	r1 := toolmedia.Refs(runMediaTool(t, c1, []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: []byte("1")}}, nil))
	r2 := toolmedia.Refs(runMediaTool(t, c2, []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: []byte("2")}}, nil))
	if r1[0].Path == r2[0].Path {
		t.Fatal("empty call ids collide")
	}
}

func TestReusedCallIDKeepsEarlierMedia(t *testing.T) {
	ctx := testCtx(t)
	first := toolmedia.Refs(runMediaTool(t, ctx, []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: []byte("one")}}, nil))
	second := toolmedia.Refs(runMediaTool(t, ctx, []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: []byte("two")}}, nil))
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("refs = %+v / %+v", first, second)
	}
	if first[0].File != "call-1-image-1.png" || second[0].File != "call-1-image-1-2.png" {
		t.Fatalf("files = %q, %q", first[0].File, second[0].File)
	}
	if filepath.Base(second[0].Path) != second[0].File {
		t.Fatalf("ref path %q does not match file %q", second[0].Path, second[0].File)
	}
	for _, c := range []struct {
		path, want string
	}{{first[0].Path, "one"}, {second[0].Path, "two"}} {
		if b, err := os.ReadFile(c.path); err != nil || string(b) != c.want {
			t.Fatalf("%s: %q %v, want %q", c.path, b, err, c.want)
		}
	}
}
