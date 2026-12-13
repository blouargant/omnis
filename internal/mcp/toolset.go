// toolset.go — omnis's own MCP toolset, replacing ADK's tool/mcptoolset.
//
// It reproduces what mcptoolset did for omnis (lazy session, one
// reconnect-and-retry on a closed connection, paginated tools/list, tool
// conversion, text rendering of a call result) and adds what it dropped: the
// tool annotations (readOnlyHint, destructiveHint, …) stay reachable through
// AnnotatedTool. Image and audio blocks are stored as session files
// and referenced from the result (see media.go).
//
// Left out on purpose (omnis does not use them): confirmation, the metadata
// provider, tool-name prefixes and the tracking headers.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/toolmedia"
)

// AnnotatedTool is a tool carrying the annotations its MCP server declared.
// The annotations are the server's claims, never verified.
type AnnotatedTool interface {
	MCPAnnotations() *mcp.ToolAnnotations
}

// serverToolset lists and calls the tools of one MCP server over one lazily
// opened session.
type serverToolset struct {
	name      string
	client    *mcp.Client
	transport mcp.Transport

	// mu is a one-slot channel rather than a mutex: connecting does network
	// I/O (and may wait on a user prompt in a lazy transport), and a waiter
	// must be able to leave when its own context ends.
	mu      chan struct{}
	session *mcp.ClientSession
	closed  bool

	// sessionOpts is passed to Connect (nil in production; tests pin an
	// older protocol version where Ping is a real round trip).
	sessionOpts *mcp.ClientSessionOptions

	// appsOff disables MCP Apps for this server (mcp_config.json apps:false).
	appsOff bool
	// permissions is the server's `permissions` setting (see Server.Permissions).
	permissions string
	// onList, when set, receives every full listing (the pool's registry of
	// tools a view may call, apps.go).
	onList func(server string, tools []*mcp.Tool)
}

func newServerToolset(name string, client *mcp.Client, transport mcp.Transport) *serverToolset {
	if client == nil {
		client = mcp.NewClient(&mcp.Implementation{Name: "omnis", Version: "dev"}, withAppsCapability(nil))
	}
	return &serverToolset{name: name, client: client, transport: transport, mu: make(chan struct{}, 1)}
}

// Name implements tool.Toolset.
func (s *serverToolset) Name() string { return s.name }

// Tools lists the server's tools (every page) and converts them.
func (s *serverToolset) Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error) {
	list, err := s.listTools(ctx)
	if err != nil {
		return nil, err
	}
	return modelToolsWith(list, s, s.name, s.appsOff, s.permissions), nil
}

// modelTools converts the listed tools the model may see: an app-only tool
// (MCP Apps visibility without "model") is never declared to the model.
func modelTools(list []*mcp.Tool, set toolCaller, server string, appsOff bool) []tool.Tool {
	return modelToolsWith(list, set, server, appsOff, "")
}

func modelToolsWith(list []*mcp.Tool, set toolCaller, server string, appsOff bool, perms string) []tool.Tool {
	out := make([]tool.Tool, 0, len(list))
	for _, t := range list {
		if t == nil {
			continue
		}
		ui := parseToolUI(server, t)
		if !ui.modelVisible() {
			continue
		}
		mt := newMCPTool(t, set)
		mt.server = server
		mt.permissions = perms
		if !appsOff {
			mt.resourceURI = ui.ResourceURI
		}
		out = append(out, mt)
	}
	return out
}

// Close closes the session. Later calls fail with mcp.ErrConnectionClosed.
func (s *serverToolset) Close() error {
	s.mu <- struct{}{}
	s.closed = true
	session := s.session
	s.session = nil
	s.unlock()
	if session != nil {
		return session.Close()
	}
	return nil
}

func (s *serverToolset) lock(ctx context.Context) error {
	select {
	case s.mu <- struct{}{}:
		if err := ctx.Err(); err != nil {
			s.unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *serverToolset) unlock() { <-s.mu }

// getSession returns the open session, connecting on first use.
func (s *serverToolset) getSession(ctx context.Context) (*mcp.ClientSession, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if s.closed {
		return nil, mcp.ErrConnectionClosed
	}
	if s.session != nil {
		return s.session, nil
	}
	session, err := s.client.Connect(ctx, s.transport, s.sessionOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to init MCP session: %w", err)
	}
	s.session = session
	return session, nil
}

// refreshSession replaces a dead session with a new one and reports whether
// it did. If the current session still answers a ping (it is alive, or
// another caller already reconnected), it is returned unchanged with
// replaced=false.
func (s *serverToolset) refreshSession(ctx context.Context, failed *mcp.ClientSession) (session *mcp.ClientSession, replaced bool, err error) {
	if err := s.lock(ctx); err != nil {
		return nil, false, err
	}
	defer s.unlock()
	if s.closed {
		return nil, false, mcp.ErrConnectionClosed
	}
	if s.session != nil {
		if s.session != failed {
			// Another caller already replaced the failed session.
			return s.session, true, nil
		}
		// On protocol 2026-07-28 and later, go-sdk refuses Ping without a
		// round trip, so the session cannot be proven alive and is replaced.
		if err := s.session.Ping(ctx, &mcp.PingParams{}); err == nil {
			return s.session, false, nil
		}
		if err := s.session.Close(); err != nil {
			log.Printf("mcp %s: closing dead session: %v", s.name, err)
		}
		s.session = nil
	}
	session, err = s.client.Connect(ctx, s.transport, s.sessionOpts)
	if err != nil {
		return nil, false, fmt.Errorf("failed to refresh MCP session: %w", err)
	}
	s.session = session
	return session, true, nil
}

// withRetry runs fn on the current session and, when it fails with a closed
// connection, reconnects and runs it once more — only when a new session
// replaced the failed one. It reports whether it reconnected.
func withRetry[T any](ctx context.Context, s *serverToolset, fn func(*mcp.ClientSession) (T, error)) (T, bool, error) {
	var zero T
	session, err := s.getSession(ctx)
	if err != nil {
		return zero, false, err
	}
	result, err := fn(session)
	if err == nil || !shouldRefreshConnection(err) {
		return result, false, err
	}
	fresh, replaced, refreshErr := s.refreshSession(ctx, session)
	if refreshErr != nil {
		return zero, false, fmt.Errorf("%w (reconnection also failed: %v)", err, refreshErr)
	}
	if !replaced {
		// The session is alive: the error came from the call itself, and
		// running it again could repeat its side effects.
		return zero, false, err
	}
	result, err = fn(fresh)
	return result, true, err
}

// shouldRefreshConnection reports whether err means the connection is gone:
// the sentinel errors ADK's mcptoolset checks, plus the jsonrpc layer's
// "connection is closing" error (code -32004), matched by type and code,
// never by text — a server's own error message may say "connection closed".
func shouldRefreshConnection(err error) bool {
	for _, target := range []error{mcp.ErrConnectionClosed, mcp.ErrSessionMissing, io.ErrClosedPipe, io.EOF} {
		if errors.Is(err, target) {
			return true
		}
	}
	var we *jsonrpc.Error
	return errors.As(err, &we) && we.Code == jsonrpcCodeConnClosing
}

// jsonrpcCodeConnClosing is go-sdk's internal jsonrpc2.ErrConnClosing code.
const jsonrpcCodeConnClosing = -32004

// listTools returns every tool, following the cursor. Cursors do not survive
// a new session, so after a reconnect the listing starts over (once).
func (s *serverToolset) listTools(ctx context.Context) ([]*mcp.Tool, error) {
	var tools []*mcp.Tool
	cursor := ""
	reconnectedOnce := false
	for {
		resp, reconnected, err := withRetry(ctx, s, func(session *mcp.ClientSession) (*mcp.ListToolsResult, error) {
			return session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list MCP tools: %w", err)
		}
		if reconnected {
			if reconnectedOnce {
				return nil, fmt.Errorf("failed to list MCP tools: connection lost again after reconnection")
			}
			reconnectedOnce = true
			cursor = ""
			tools = nil
			continue
		}
		tools = append(tools, resp.Tools...)
		if resp.NextCursor == "" {
			if s.onList != nil {
				s.onList(s.name, tools)
			}
			return tools, nil
		}
		cursor = resp.NextCursor
	}
}

func (s *serverToolset) callTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	res, _, err := withRetry(ctx, s, func(session *mcp.ClientSession) (*mcp.CallToolResult, error) {
		return session.CallTool(ctx, params)
	})
	return res, err
}

func (s *serverToolset) readResource(ctx context.Context, params *mcp.ReadResourceParams) (*mcp.ReadResourceResult, error) {
	res, _, err := withRetry(ctx, s, func(session *mcp.ClientSession) (*mcp.ReadResourceResult, error) {
		return session.ReadResource(ctx, params)
	})
	return res, err
}

// toolCaller runs a tools/call: the server's shared session, or — for an
// OAuth server — the session of the calling owner.
type toolCaller interface {
	callTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error)
}

// mcpTool is one MCP server tool exposed to the model.
type mcpTool struct {
	name        string
	description string
	decl        *genai.FunctionDeclaration
	annotations *mcp.ToolAnnotations
	set         toolCaller

	// server is the MCP server's name; resourceURI the tool's MCP Apps view
	// ("" = none, or apps off for the server).
	server      string
	resourceURI string
	// permissions is the server's `permissions` setting.
	permissions string
}

func newMCPTool(t *mcp.Tool, set toolCaller) *mcpTool {
	decl := &genai.FunctionDeclaration{Name: t.Name, Description: t.Description}
	if t.InputSchema != nil {
		decl.ParametersJsonSchema = t.InputSchema
	}
	if t.OutputSchema != nil {
		decl.ResponseJsonSchema = t.OutputSchema
	}
	return &mcpTool{name: t.Name, description: t.Description, decl: decl, annotations: t.Annotations, set: set}
}

func (t *mcpTool) Name() string                            { return t.name }
func (t *mcpTool) Description() string                     { return t.description }
func (t *mcpTool) IsLongRunning() bool                     { return false }
func (t *mcpTool) Declaration() *genai.FunctionDeclaration { return t.decl }
func (t *mcpTool) MCPAnnotations() *mcp.ToolAnnotations    { return t.annotations }

// MCPConnectorPermissions is the server's `permissions` setting ("" = automatic).
func (t *mcpTool) MCPConnectorPermissions() string { return t.permissions }

// PermissionName is the name the tool's calls are evaluated under —
// mcp__<server>__<tool>, Claude Code's naming, the same as an MCP App's call of
// it — by the permission gate, the approval cache, persisted rules, hooks and
// clearances (core/permissions.PermissionNamed). The model still calls the
// bare name. A tool built without a server keeps its bare name.
func (t *mcpTool) PermissionName() string {
	if t.server == "" {
		return t.name
	}
	return "mcp__" + t.server + "__" + t.name
}
func (t *mcpTool) ProcessRequest(_ adk.ToolContext, req *model.LLMRequest) error {
	return toolutils.PackTool(req, t)
}

// Run calls the tool and renders its result. A tool call is where an OAuth
// sign-in may be asked (never a listing), so the context is marked first.
func (t *mcpTool) Run(ctx adk.ToolContext, args any) (map[string]any, error) {
	cctx, end := toolCallContext(ctx)
	defer end()
	res, err := t.set.callTool(cctx, &mcp.CallToolParams{Name: t.name, Arguments: args})
	if err != nil {
		return nil, fmt.Errorf("failed to call MCP tool %q with err: %w", t.name, err)
	}
	if res.IsError {
		msg := "Tool execution failed."
		if details := formatMCPContent(res.Content, nil); details != "" {
			msg += " Details: " + details
		}
		return nil, errors.New(msg)
	}
	store := newMediaStore(mediaSessionID(ctx), ctx.FunctionCallID())
	text := formatMCPContent(res.Content, store)
	out := map[string]any{"output": text}
	if res.StructuredContent != nil {
		out["output"] = res.StructuredContent
	}
	if len(store.refs) > 0 {
		out[toolmedia.Key] = store.refs
	}
	if t.resourceURI != "" && AppsEnabled() {
		if ref, ok := saveAppCall(mediaSessionID(ctx), ctx.FunctionCallID(), t.server, t.name, t.resourceURI, args, res); ok {
			out[UIKey] = ref
		}
	}
	return out, nil
}

// toolCallContext marks ctx as a tool call (where an OAuth sign-in may be
// asked) until end is called, and keeps its user-facing session reachable
// through the context values, which outlive the wrapping.
func toolCallContext(ctx adk.ToolContext) (context.Context, func()) {
	return beginToolCall(events.WithRootSession(ctx, mediaSessionID(ctx)))
}

// mediaSessionID is the user-facing session of the call: the root session
// planted by the surface (a sub-agent's own session id is ephemeral), else
// the tool context's.
func mediaSessionID(ctx adk.ToolContext) string {
	if id := events.RootSessionFromContext(ctx); id != "" {
		return id
	}
	return ctx.SessionID()
}

// formatMCPContent renders content blocks as text, in order. Plain text
// blocks are joined as is; any other block is put on its own line. Text,
// embedded resources and resource links render as ADK's mcptoolset did.
func formatMCPContent(contents []mcp.Content, store *mediaStore) string {
	type block struct {
		text  string
		plain bool
	}
	blocks := make([]block, 0, len(contents))
	images, audios := 0, 0
	for _, c := range contents {
		b := block{}
		switch c := c.(type) {
		case nil:
			b.text = "[MCP content: unavailable]"
		case *mcp.TextContent:
			if c == nil {
				b.text = "[MCP text content: unavailable]"
			} else {
				b.text, b.plain = c.Text, true
			}
		case *mcp.EmbeddedResource:
			if kind, data, mt, ok := embeddedMedia(c); ok {
				if kind == "image" {
					images++
					b.text = mediaText(store, kind, images, mt, data)
				} else {
					audios++
					b.text = mediaText(store, kind, audios, mt, data)
				}
			} else {
				b.text = formatEmbeddedResource(c)
			}
		case *mcp.ResourceLink:
			b.text = formatResourceLink(c)
		case *mcp.ImageContent:
			images++
			if c == nil {
				b.text = fmt.Sprintf("[image %d: unavailable]", images)
			} else {
				b.text = mediaText(store, "image", images, c.MIMEType, c.Data)
			}
		case *mcp.AudioContent:
			audios++
			if c == nil {
				b.text = fmt.Sprintf("[audio %d: unavailable]", audios)
			} else {
				b.text = mediaText(store, "audio", audios, c.MIMEType, c.Data)
			}
		default:
			b.text = "[MCP content: unsupported]"
		}
		blocks = append(blocks, b)
	}

	var out strings.Builder
	var prev *block
	for i := range blocks {
		b := &blocks[i]
		if b.text == "" {
			continue
		}
		if prev != nil && (!prev.plain || !b.plain) &&
			!strings.HasSuffix(prev.text, "\n") && !strings.HasPrefix(b.text, "\n") {
			out.WriteByte('\n')
		}
		out.WriteString(b.text)
		prev = b
	}
	return out.String()
}

// mediaText stores the block when a store is given, else renders the plain
// stand-in line.
func mediaText(store *mediaStore, kind string, n int, mimeType string, data []byte) string {
	if store == nil {
		return formatMediaLine(kind, n, mimeType, len(data))
	}
	return store.save(kind, n, mimeType, data)
}

// embeddedMedia reports an embedded resource whose blob is an image or audio.
func embeddedMedia(c *mcp.EmbeddedResource) (kind string, data []byte, mimeType string, ok bool) {
	if c == nil || c.Resource == nil || len(c.Resource.Blob) == 0 || c.Resource.Text != "" {
		return "", nil, "", false
	}
	mt := c.Resource.MIMEType
	switch {
	case strings.HasPrefix(mt, "image/"):
		return "image", c.Resource.Blob, mt, true
	case strings.HasPrefix(mt, "audio/"):
		return "audio", c.Resource.Blob, mt, true
	}
	return "", nil, "", false
}

// formatMediaLine is the one-line stand-in for an image or audio block:
// "[image 1: image/png, 182 KB]".
func formatMediaLine(kind string, n int, mimeType string, size int) string {
	if mimeType == "" {
		mimeType = "unknown type"
	}
	return fmt.Sprintf("[%s %d: %s, %s]", kind, n, mimeType, formatSize(size))
}

// formatSize renders a byte count for a media line.
func formatSize(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d bytes", n)
	case n < 1024*1024:
		return fmt.Sprintf("%d KB", (n+512)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func formatEmbeddedResource(c *mcp.EmbeddedResource) string {
	if c == nil || c.Resource == nil {
		return "[MCP embedded resource: unavailable]"
	}
	r := c.Resource
	attrs := resourceAttributes(r.URI, r.MIMEType)
	if r.Text != "" {
		if len(r.Blob) > 0 {
			attrs = append(attrs, fmt.Sprintf("size=%d bytes", len(r.Blob)))
		}
		return formatContentLabel("embedded resource", attrs) + "\n" + r.Text
	}
	if text, ok := decodeTextBlob(r.Blob, r.MIMEType); ok {
		return formatContentLabel("embedded resource", attrs) + "\n" + text
	}
	if len(r.Blob) > 0 {
		attrs = append(attrs, fmt.Sprintf("size=%d bytes", len(r.Blob)))
	}
	return formatContentLabel("embedded resource", attrs)
}

func formatResourceLink(c *mcp.ResourceLink) string {
	if c == nil {
		return "[MCP resource link: unavailable]"
	}
	attrs := resourceAttributes(c.URI, c.MIMEType)
	if c.Name != "" {
		attrs = append(attrs, fmt.Sprintf("name=%q", c.Name))
	}
	if c.Title != "" {
		attrs = append(attrs, fmt.Sprintf("title=%q", c.Title))
	}
	if c.Description != "" {
		attrs = append(attrs, fmt.Sprintf("description=%q", c.Description))
	}
	if c.Size != nil {
		attrs = append(attrs, fmt.Sprintf("size=%d bytes", *c.Size))
	}
	return formatContentLabel("resource link", attrs)
}

func resourceAttributes(uri, mimeType string) []string {
	attrs := make([]string, 0, 2)
	if uri != "" {
		attrs = append(attrs, fmt.Sprintf("uri=%q", uri))
	}
	if mimeType != "" {
		attrs = append(attrs, fmt.Sprintf("mimeType=%q", mimeType))
	}
	return attrs
}

func formatContentLabel(kind string, attrs []string) string {
	if len(attrs) == 0 {
		return "[MCP " + kind + "]"
	}
	return "[MCP " + kind + ": " + strings.Join(attrs, ", ") + "]"
}

// decodeTextBlob returns the blob as text when its MIME type is textual and
// its charset is UTF-8 or ASCII (absent = UTF-8), as ADK's mcptoolset did.
func decodeTextBlob(blob []byte, mimeType string) (string, bool) {
	if len(blob) == 0 {
		return "", false
	}
	declaresCharset := hasMIMECharsetParameter(mimeType)
	mediaType, params, err := mime.ParseMediaType(mimeType)
	if err != nil && (!errors.Is(err, mime.ErrInvalidMediaParameter) || declaresCharset) {
		return "", false
	}
	if !isTextMediaType(mediaType) {
		return "", false
	}
	charset, parsed := params["charset"]
	if declaresCharset && !parsed {
		return "", false
	}
	switch strings.ToLower(charset) {
	case "", "utf-8", "utf8":
		if !utf8.Valid(blob) {
			return "", false
		}
	case "us-ascii", "ascii":
		for _, b := range blob {
			if b >= utf8.RuneSelf {
				return "", false
			}
		}
	default:
		return "", false
	}
	return string(blob), true
}

// hasMIMECharsetParameter reports whether value declares a charset parameter,
// even one mime.ParseMediaType would reject (from ADK's mcptoolset).
func hasMIMECharsetParameter(value string) bool {
	_, params, ok := strings.Cut(value, ";")
	if !ok {
		return false
	}
	start := 0
	inQuote := false
	for i := 0; i <= len(params); i++ {
		if i != len(params) {
			switch params[i] {
			case '\\':
				if inQuote && i+1 < len(params) {
					i++
				}
				continue
			case '"':
				if inQuote {
					if _, _, err := mime.ParseMediaType("text/plain;" + params[start:i+1]); err != nil {
						return true
					}
				} else {
					_, prefix, ok := strings.Cut(params[start:i], "=")
					if !ok || strings.TrimSpace(prefix) != "" {
						return true
					}
				}
				inQuote = !inQuote
				continue
			}
		}
		if i != len(params) && (params[i] != ';' || inQuote) {
			continue
		}
		name, _, _ := strings.Cut(params[start:i], "=")
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "charset" || strings.HasPrefix(name, "charset*") {
			return true
		}
		start = i + 1
	}
	return inQuote
}

func isTextMediaType(mediaType string) bool {
	if strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml") {
		return true
	}
	switch mediaType {
	case "application/json", "application/javascript", "application/toml", "application/x-www-form-urlencoded",
		"application/xml", "application/x-yaml", "application/yaml":
		return true
	}
	return false
}

var (
	_ tool.Toolset  = (*serverToolset)(nil)
	_ io.Closer     = (*serverToolset)(nil)
	_ AnnotatedTool = (*mcpTool)(nil)
)
