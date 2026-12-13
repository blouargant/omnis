package agent

import (
	"fmt"
	"strings"
	"sync"

	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
)

// envToolsetsOf returns the environment toolsets among an agent's toolsets,
// looking through the MCP deferral and collection-filter wrappers.
func envToolsetsOf(sets []tool.Toolset) []*environmentToolset {
	var out []*environmentToolset
	for _, ts := range sets {
		if d, ok := ts.(*deferredMCPToolset); ok {
			ts = d.src
		}
		if e, ok := unwrapCollectionFilter(ts).(*environmentToolset); ok {
			out = append(out, e)
		}
	}
	return out
}

// mcpEnvNotes remembers, per session and connector, the environment the agent
// was last told about, to note a change once. Bounded: past envNotesMaxSessions
// sessions the whole map is reset (a switch is then not noted for sessions
// seen before the reset — a harmless loss of one sentence).
type mcpEnvNotes struct {
	mu   sync.Mutex
	last map[string]map[string]string
}

const envNotesMaxSessions = 256

func newMCPEnvNotes() *mcpEnvNotes {
	return &mcpEnvNotes{last: map[string]map[string]string{}}
}

// swap records cur for (sid, connector) and returns the previous value.
func (n *mcpEnvNotes) swap(sid, connector, cur string) (prev string, had bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m := n.last[sid]
	if m == nil {
		if len(n.last) >= envNotesMaxSessions {
			n.last = map[string]map[string]string{}
		}
		m = map[string]string{}
		n.last[sid] = m
	}
	prev, had = m[connector]
	m[connector] = cur
	return prev, had
}

// mcpEnvText is the text appended to the system instruction for sid: one line
// per connector naming its environment, plus a note for each environment that
// changed since the previous call.
func mcpEnvText(sid string, sets []*environmentToolset, notes *mcpEnvNotes) string {
	var b strings.Builder
	for _, ts := range sets {
		srv, label, ok := ts.Resolved(sid)
		cur := ""
		if ok {
			if label == "" {
				// no label configured: fall back to the server name
				label = srv
			}
			cur = label
			fmt.Fprintf(&b, "MCP connector %q: environment %q.\n", ts.connector, cur)
		} else {
			fmt.Fprintf(&b, "MCP connector %q has no environment selected in this collection; its tools are unavailable. Ask the user to choose one in the collection settings.\n", ts.connector)
		}
		if notes != nil {
			if prev, had := notes.swap(sid, ts.connector, cur); had && prev != cur {
				fmt.Fprintf(&b, "The environment of MCP connector %q changed from %q to %q: results obtained before this point came from %q.\n",
					ts.connector, envName(prev), envName(cur), envName(prev))
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// collectionNotesKey is the mcpEnvNotes key under which a session's
// collection server list is remembered (no connector can be named so).
const collectionNotesKey = "\x00collection"

// collectionConnectorsText is the line appended to the system instruction for
// sid naming the session's collection servers mounted on this agent:
//
//	Collection connectors: a, b (a replaces your c tools; tools loaded on demand: call tool_search with "b").
//
// plus a one-time note when the list changed since the previous call. No
// server and no change ⇒ "" (no-op contract). Stable between calls for an
// unchanged list and deferral decision (prompt cache).
func collectionConnectorsText(sid string, coll *collectionToolset, notes *mcpEnvNotes) string {
	if coll == nil {
		return ""
	}
	servers := coll.Servers(sid)
	var b strings.Builder
	if len(servers) > 0 {
		var extras []string
		replaced := coll.replaced(sid)
		for _, srv := range servers {
			var own []string
			for _, o := range replaced[strings.ToLower(srv)] {
				// The agent's own copy of this same server is not "replaced".
				if !strings.EqualFold(o, srv) {
					own = append(own, o)
				}
			}
			if len(own) > 0 {
				extras = append(extras, fmt.Sprintf("%s replaces your %s tools", srv, strings.Join(own, " and ")))
			}
		}
		if dec := coll.deferredNow(sid); len(dec) > 0 {
			var quoted []string
			for _, srv := range servers {
				if dec[strings.ToLower(srv)] {
					quoted = append(quoted, fmt.Sprintf("%q", srv))
				}
			}
			if len(quoted) > 0 {
				extras = append(extras, "tools loaded on demand: call tool_search with "+strings.Join(quoted, " or "))
			}
		}
		b.WriteString("Collection connectors: " + strings.Join(servers, ", "))
		if len(extras) > 0 {
			b.WriteString(" (" + strings.Join(extras, "; ") + ")")
		}
		b.WriteString(".\n")
	}
	if notes != nil {
		cur := strings.Join(servers, "\x00")
		if prev, had := notes.swap(sid, collectionNotesKey, cur); had && prev != cur {
			if note := collectionChangeNote(prev, servers); note != "" {
				b.WriteString(note + "\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// collectionChangeNote describes the change from the list prev (names joined
// by NUL) to cur, or "" when the set of names is the same (a reorder).
func collectionChangeNote(prev string, cur []string) string {
	var before []string
	if prev != "" {
		before = strings.Split(prev, "\x00")
	}
	has := func(list []string, n string) bool {
		for _, x := range list {
			if strings.EqualFold(x, n) {
				return true
			}
		}
		return false
	}
	var added, removed []string
	for _, n := range cur {
		if !has(before, n) {
			added = append(added, n)
		}
	}
	for _, n := range before {
		if !has(cur, n) {
			removed = append(removed, n)
		}
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "added "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		parts = append(parts, "removed "+strings.Join(removed, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Collection connectors changed: " + strings.Join(parts, ", ") + "."
}

func envName(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// mcpEnvPlugin tells the root which environment each connector uses in the
// session, and which collection MCP servers it gets (coll, may be nil).
// Mounted on non-router roots that mount a connector or hold a collection
// toolset. Sub-agents get no such line (root-only, like the environment line).
func mcpEnvPlugin(name string, sets []*environmentToolset, coll *collectionToolset) (*plugin.Plugin, error) {
	notes := newMCPEnvNotes()
	return plugin.New(plugin.Config{
		Name: name,
		BeforeModelCallback: llmagent.BeforeModelCallback(
			func(ctx adk.CallbackContext, req *model.LLMRequest) (*model.LLMResponse, error) {
				if req == nil {
					return nil, nil
				}
				sid := envSessionID(ctx)
				text := mcpEnvText(sid, sets, notes)
				if ct := collectionConnectorsText(sid, coll, notes); ct != "" {
					if text != "" {
						text += "\n"
					}
					text += ct
				}
				if text == "" {
					return nil, nil
				}
				if req.Config == nil {
					req.Config = &genai.GenerateContentConfig{}
				}
				part := &genai.Part{Text: "\n\n" + text}
				if req.Config.SystemInstruction == nil {
					req.Config.SystemInstruction = &genai.Content{Parts: []*genai.Part{{Text: text}}}
				} else {
					req.Config.SystemInstruction.Parts = append(req.Config.SystemInstruction.Parts, part)
				}
				return nil, nil
			},
		),
	})
}
