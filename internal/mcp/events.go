// events.go — a stateless client of the MCP Events extension
// (io.modelcontextprotocol/events) over HTTP: events/list and events/poll.
//
// go-sdk does not implement the extension and offers no generic request on a
// session, so omnis posts the JSON-RPC itself. Each request stands alone (the
// 2026-07-28 stateless HTTP rule): no initialize, no Mcp-Session-Id; the
// protocol version, client info and client capabilities ride in
// params._meta. Polls run outside any tool call (a background watcher), so
// credentials are never asked for here: an OAuth server uses the owner's
// stored token, a header-authenticated one the owner's already-given
// ${input:} answers.
package mcp

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// EventsExtension is the extension id declared in client capabilities.
	EventsExtension = "io.modelcontextprotocol/events"
	// EventsProtocolVersion is the MCP protocol version events requests use.
	EventsProtocolVersion = "2026-07-28"

	eventsClientName = "omnis"
	// eventsClientVersion matches the version the pooled MCP clients report.
	eventsClientVersion = "dev"
	// eventsMaxBody bounds a response read.
	eventsMaxBody = 8 << 20
	// eventsMaxListPages bounds the events/list pages followed.
	eventsMaxListPages = 20

	rpcMethodNotFound = -32601
	// rpcForbidden (-32024) is read as "sign in": IA Parc may also answer it
	// for a missing read right while signed in (to verify live), which is why
	// the status reads "sign-in or access needed" and the server's message is
	// kept in the error.
	rpcForbidden = -32024
)

var (
	// ErrEventsUnsupported: the server does not implement the method asked
	// (JSON-RPC -32601).
	ErrEventsUnsupported = errors.New("mcp: the server does not support events")
	// ErrNeedsSignIn: the owner has no usable token for the server (none
	// stored, a refresh refused, HTTP 401 or JSON-RPC -32024 — which may
	// also mean a missing access right).
	ErrNeedsSignIn = errors.New("mcp: sign in to the server first")
	// ErrNeedsInput: a header of the server uses an ${input:} the owner has
	// not answered yet.
	ErrNeedsInput = errors.New("mcp: an input of the server's headers must be answered first")
	// ErrServerNotPooled: no HTTP server of that name is in the pool (not
	// configured, or no agent instance has acquired it yet).
	ErrServerNotPooled = errors.New("mcp: server not in the pool")
)

// EventType is one event type a server publishes (events/list).
type EventType struct {
	Name          string          `json:"name"`
	Description   string          `json:"description,omitempty"`
	Delivery      []string        `json:"delivery,omitempty"`
	InputSchema   json.RawMessage `json:"inputSchema,omitempty"`
	PayloadSchema json.RawMessage `json:"payloadSchema,omitempty"`
}

// Event is one event returned by events/poll.
type Event struct {
	EventID   string          `json:"eventId"`
	Name      string          `json:"name"`
	Timestamp string          `json:"timestamp,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Cursor    *string         `json:"cursor,omitempty"`
}

// PollRequest is one events/poll. A nil Cursor polls "from now"; MaxEvents 0
// leaves the limit to the server.
type PollRequest struct {
	Name      string
	Arguments map[string]any
	Cursor    *string
	MaxEvents int
}

// PollResult is the answer of one events/poll.
type PollResult struct {
	Events     []Event `json:"events"`
	Cursor     *string `json:"cursor"`
	Truncated  bool    `json:"truncated"`
	HasMore    bool    `json:"hasMore"`
	NextPollMs int     `json:"nextPollMs"`
}

// mcpOwner maps the owner of a request made outside any tool call to the key
// tool calls use for the same user: with no owner resolver (one user per
// process) tool calls run as "" (ownerOf), so the stored token, its refreshing
// source and the input cache must be reached as "" too — a second source over
// the same stored token would race the tool side on the refresh token.
func mcpOwner(owner string) string {
	ownerMu.RLock()
	scoped := ownerResolver != nil
	ownerMu.RUnlock()
	if !scoped {
		return ""
	}
	return owner
}

// eventsReqID numbers the JSON-RPC requests of this process.
var eventsReqID atomic.Int64

// EventServers returns the names of the pooled HTTP servers (OAuth or not),
// sorted.
func (p *Pool) EventServers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, e := range p.entries {
		if e.srv.TransportKind() == TransportHTTP && !slices.Contains(out, e.srv.Name) {
			out = append(out, e.srv.Name)
		}
	}
	slices.Sort(out)
	return out
}

// ListEvents returns the event types server publishes, as seen by owner.
func (p *Pool) ListEvents(ctx context.Context, server, owner string) ([]EventType, error) {
	var out []EventType
	var cursor string
	for page := 0; page < eventsMaxListPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := p.eventsCall(ctx, server, owner, "events/list", "", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Events     []EventType `json:"events"`
			EventTypes []EventType `json:"eventTypes"`
			NextCursor string      `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("mcp %s: events/list: invalid result: %w", server, err)
		}
		out = append(out, res.Events...)
		out = append(out, res.EventTypes...)
		if res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

// PollEvents runs one events/poll on server for owner.
func (p *Pool) PollEvents(ctx context.Context, server, owner string, req PollRequest) (PollResult, error) {
	params := map[string]any{"name": req.Name, "cursor": req.Cursor}
	if req.Arguments != nil {
		params["arguments"] = req.Arguments
	}
	if req.MaxEvents > 0 {
		params["maxEvents"] = req.MaxEvents
	}
	raw, err := p.eventsCall(ctx, server, owner, "events/poll", req.Name, params)
	if err != nil {
		return PollResult{}, err
	}
	var res PollResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return PollResult{}, fmt.Errorf("mcp %s: events/poll: invalid result: %w", server, err)
	}
	return res, nil
}

// eventsTarget is what a request to one server needs.
type eventsTarget struct {
	srv    Server
	inputs []Input
	oauth  *oauthServer
}

// eventsTarget returns the newest pooled configuration of an HTTP server.
func (p *Pool) eventsTarget(server string) (eventsTarget, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *poolEntry
	for _, e := range p.entries {
		if e.srv.Name != server || e.srv.TransportKind() != TransportHTTP {
			continue
		}
		if best == nil || cmp.Compare(e.seq, best.seq) > 0 {
			best = e
		}
	}
	if best == nil {
		return eventsTarget{}, notPooledError(server)
	}
	return eventsTarget{srv: best.srv, inputs: best.inputs, oauth: best.handle.oauth}, nil
}

// notPooledError names the server and matches ErrServerNotPooled.
type notPooledError string

func (e notPooledError) Error() string        { return fmt.Sprintf("mcp: no HTTP server named %q", string(e)) }
func (e notPooledError) Is(target error) bool { return target == ErrServerNotPooled }

// expandCached replaces every ${input:} of text with owner's cached answer;
// a missing answer is ErrNeedsInput (never asked here).
func (p *Pool) expandCached(t eventsTarget, owner, what, text string) (string, error) {
	var rerr error
	out := inputRefRe.ReplaceAllStringFunc(text, func(m string) string {
		if rerr != nil {
			return m
		}
		id := inputRefRe.FindStringSubmatch(m)[1]
		if _, ok := lookupInput(t.inputs, id); !ok {
			rerr = fmt.Errorf("mcp server %q: %s uses unknown input %q", t.srv.Name, what, id)
			return m
		}
		v, ok := p.resolver.cachedFor(owner, id)
		if !ok {
			rerr = fmt.Errorf("mcp %s: %w", t.srv.Name, ErrNeedsInput)
			return m
		}
		return v
	})
	return out, rerr
}

// rpcOptions tunes one stateless call: the response cap, the extension
// declared in the client capabilities and the error -32601 maps to.
type rpcOptions struct {
	maxBody     int
	extension   string
	unsupported error
}

// eventsCall posts one JSON-RPC request of the Events extension.
func (p *Pool) eventsCall(ctx context.Context, server, owner, method, name string, params map[string]any) (json.RawMessage, error) {
	return p.statelessCall(ctx, server, owner, method, name, params, rpcOptions{
		maxBody: eventsMaxBody, extension: EventsExtension, unsupported: ErrEventsUnsupported,
	})
}

// statelessCall posts one JSON-RPC request and returns its result.
// nameMethods are the methods whose Mcp-Name header is required.
var nameMethods = map[string]bool{"tools/call": true, "resources/read": true, "prompts/get": true}

// headerValue returns s as an MCP header value: as is when it is visible
// ASCII without leading/trailing blanks, else Base64-wrapped
// (=?base64?…?=, SEP-2243), like go-sdk's encodeHeaderValue.
func headerValue(s string) string {
	wrap := s != "" && (s[0] == ' ' || s[0] == '\t' || s[len(s)-1] == ' ' || s[len(s)-1] == '\t' ||
		(strings.HasPrefix(s, "=?base64?") && strings.HasSuffix(s, "?=")))
	for i := 0; i < len(s) && !wrap; i++ {
		if c := s[i]; c < 0x20 || c > 0x7e {
			wrap = true
		}
	}
	if !wrap {
		return s
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}

func (p *Pool) statelessCall(ctx context.Context, server, owner, method, name string, params map[string]any, opt rpcOptions) (json.RawMessage, error) {
	owner = mcpOwner(owner)
	t, err := p.eventsTarget(server)
	if err != nil {
		return nil, err
	}
	endpoint, err := p.expandCached(t, owner, "url", t.srv.URL)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{}
	for k, v := range t.srv.Headers {
		if t.oauth != nil && strings.EqualFold(k, "Authorization") {
			continue // the OAuth token's
		}
		val, err := p.expandCached(t, owner, "header "+k, v)
		if err != nil {
			return nil, err
		}
		headers[k] = val
	}
	if t.oauth != nil {
		tok, err := t.oauth.storedAccessToken(owner)
		if err != nil {
			return nil, fmt.Errorf("mcp %s: %w", server, err)
		}
		headers["Authorization"] = "Bearer " + tok
	}

	// SEP-2575 per-request keys (go-sdk's MetaKey* names): a stateless
	// server rejects the bare "protocolVersion"/"clientInfo" with -32602.
	params["_meta"] = map[string]any{
		mcp.MetaKeyProtocolVersion: EventsProtocolVersion,
		mcp.MetaKeyClientInfo:      map[string]any{"name": eventsClientName, "version": eventsClientVersion},
		mcp.MetaKeyClientCapabilities: map[string]any{
			"extensions": statelessExtensions(opt.extension),
		},
	}
	id := eventsReqID.Add(1)
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, fmt.Errorf("mcp %s: %s: %w", server, method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("mcp %s: %s: %w", server, method, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", EventsProtocolVersion)
	req.Header.Set("Mcp-Method", method)
	if name != "" || nameMethods[method] {
		// Required (present, even empty) for these methods by the 2026-07-28
		// standard headers; a go-sdk server answers -32020 without it.
		req.Header.Set("Mcp-Name", headerValue(name))
	}

	resp, err := p.oauthEnv().httpClient().Do(req)
	if err != nil {
		// A *url.Error names the URL, which may hold a resolved ${input:}.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("mcp %s: %s: %w", server, method, err)
	}
	defer drainClose(resp)
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("mcp %s: %w", server, ErrNeedsSignIn)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(opt.maxBody)+1))
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("mcp %s: %s: reading the response: %w", server, method, err)
	}
	if len(data) > opt.maxBody {
		return nil, fmt.Errorf("mcp %s: %s: response too large (over %d bytes)", server, method, opt.maxBody)
	}
	msg, perr := parseRPCResponse(resp.Header.Get("Content-Type"), data, id)
	if perr != nil {
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("mcp %s: %s: HTTP %d", server, method, resp.StatusCode)
		}
		return nil, fmt.Errorf("mcp %s: %s: %w", server, method, perr)
	}
	if msg.Error != nil {
		switch msg.Error.Code {
		case rpcMethodNotFound:
			return nil, fmt.Errorf("mcp %s: %s: %w", server, method, opt.unsupported)
		case rpcForbidden:
			return nil, fmt.Errorf("mcp %s: %s: %s (code %d): %w", server, method, msg.Error.Message, msg.Error.Code, ErrNeedsSignIn)
		}
		return nil, fmt.Errorf("mcp %s: %s: %s (code %d)", server, method, msg.Error.Message, msg.Error.Code)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("mcp %s: %s: HTTP %d", server, method, resp.StatusCode)
	}
	if len(msg.Result) == 0 {
		return nil, fmt.Errorf("mcp %s: %s: empty result", server, method)
	}
	return msg.Result, nil
}

// rpcResponse is a JSON-RPC 2.0 response.
type rpcResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// parseRPCResponse reads the response to request id from a JSON body or from
// a text/event-stream body (the first data message answering id).
func parseRPCResponse(contentType string, data []byte, id int64) (rpcResponse, error) {
	want := fmt.Sprint(id)
	mt, _, _ := mime.ParseMediaType(contentType)
	if mt != "text/event-stream" {
		var msg rpcResponse
		if err := json.Unmarshal(data, &msg); err != nil {
			return rpcResponse{}, fmt.Errorf("invalid JSON-RPC response: %w", err)
		}
		if !idMatches(msg.ID, want) {
			return rpcResponse{}, fmt.Errorf("JSON-RPC response id %s does not answer request %s", msg.ID, want)
		}
		return msg, nil
	}
	var buf []string
	try := func() (rpcResponse, bool) {
		if len(buf) == 0 {
			return rpcResponse{}, false
		}
		var msg rpcResponse
		err := json.Unmarshal([]byte(strings.Join(buf, "\n")), &msg)
		buf = buf[:0]
		if err != nil || (msg.Result == nil && msg.Error == nil) {
			return rpcResponse{}, false
		}
		if !idMatches(msg.ID, want) {
			return rpcResponse{}, false
		}
		return msg, true
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), len(data)+1)
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		switch {
		case line == "":
			if msg, ok := try(); ok {
				return msg, nil
			}
		case strings.HasPrefix(line, "data:"):
			buf = append(buf, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if msg, ok := try(); ok {
		return msg, nil
	}
	return rpcResponse{}, errors.New("no JSON-RPC response in the event stream")
}

// idMatches reports whether a response id answers request want. An absent or
// null id is accepted (a server may answer an unparsable request so).
func idMatches(id json.RawMessage, want string) bool {
	if len(id) == 0 || string(id) == "null" {
		return true
	}
	return strings.Trim(string(id), `"`) == want
}
