package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/configedit"
)

// sectionETag is a strong validator for a parsed config section: the first 32
// hex chars of sha256 over its JSON (encoding/json sorts map keys, so the
// result is deterministic).
func sectionETag(data any) string {
	b, _ := json.Marshal(data)
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:])[:32] + `"`
}

// ifMatchMatches compares an If-Match header with the current ETag, ignoring a
// weak prefix and surrounding quotes on both sides. An empty header means "no
// check requested".
func ifMatchMatches(header, etag string) bool {
	if strings.TrimSpace(header) == "" {
		return true
	}
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimPrefix(s, "W/")
		return strings.Trim(s, `"`)
	}
	return norm(header) == norm(etag)
}

// sectionLocks serialises the PUTs of one parsed section, so the If-Match
// check and the write are one step: two PUTs carrying the same ETag cannot
// both pass the check before either has written.
var sectionLocks sync.Map // section name -> *sync.Mutex

func sectionLock(name string) *sync.Mutex {
	mu, _ := sectionLocks.LoadOrStore(name, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// etagSource is what a section's ETag is computed over. For "agent" the parsed
// view is enriched with the RESOLVED runtime view (model, source,
// recommended_model…), which changes when models.json or a layer changes
// without any agent file being edited — a spurious 409 for the editor. So the
// agent ETag covers the authored files only: the merged agents.json plus, for
// every agent of the view, its merged agent.json entry and instruction.
func etagSource(name string, data any) (any, error) {
	if name != "agent" {
		return data, nil
	}
	section, _, err := configedit.LoadMergedSection("agents.json")
	if err != nil {
		return nil, err
	}
	agentsOut := map[string]any{}
	if m, ok := data.(map[string]any); ok {
		list, _ := m["agents"].([]any)
		for _, a := range list {
			am, _ := a.(map[string]any)
			n, _ := am["name"].(string)
			if n == "" {
				continue
			}
			entry, _, _, rerr := configedit.ReadAgentEntry(n)
			if rerr != nil {
				entry = nil
			}
			agentsOut[n] = map[string]any{
				"entry":       entry,
				"instruction": agent.ReadAgentInstruction(n),
			}
		}
	}
	return map[string]any{"section": section, "agents": agentsOut}, nil
}

// viewETag is sectionETag over etagSource.
func viewETag(name string, data any) string {
	src, err := etagSource(name, data)
	if err != nil {
		src = data
	}
	return sectionETag(src)
}
