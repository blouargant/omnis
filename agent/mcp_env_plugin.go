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
// looking through the MCP deferral wrapper.
func envToolsetsOf(sets []tool.Toolset) []*environmentToolset {
	var out []*environmentToolset
	for _, ts := range sets {
		switch t := ts.(type) {
		case *environmentToolset:
			out = append(out, t)
		case *deferredMCPToolset:
			if e, ok := t.src.(*environmentToolset); ok {
				out = append(out, e)
			}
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

func envName(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// mcpEnvPlugin tells the root which environment each connector uses in the
// session. Mounted on non-router roots that mount a connector.
func mcpEnvPlugin(name string, sets []*environmentToolset) (*plugin.Plugin, error) {
	notes := newMCPEnvNotes()
	return plugin.New(plugin.Config{
		Name: name,
		BeforeModelCallback: llmagent.BeforeModelCallback(
			func(ctx adk.CallbackContext, req *model.LLMRequest) (*model.LLMResponse, error) {
				if req == nil {
					return nil, nil
				}
				text := mcpEnvText(envSessionID(ctx), sets, notes)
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
