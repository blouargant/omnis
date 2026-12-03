package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"

	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/hooks"
	"github.com/blouargant/omnis/internal/paths"
)

// sectionOrigins reports, for each list of the merged permissions or hooks
// document, the layer ("system" | "user" | "local") each entry comes from: the
// LOWEST layer whose own file lists it (decoded JSON deep-equal). Keys are
// "permissions.allow|ask|deny" for permissions.json and "hooks.<Event>" for
// hooks.json; each array is aligned with the merged list. An entry that no
// layer file lists (it should not happen: the merge only keeps listed
// entries) gets "".
func sectionOrigins(filename string) (map[string][]string, error) {
	merged, _, err := configedit.LoadMergedSection(filename)
	if err != nil {
		return nil, err
	}
	// layers: low → high, each with its own decoded lists per key.
	type layer struct {
		name  string
		lists map[string][]any
	}
	var layers []layer
	for _, p := range paths.ConfigLayers(filename) {
		data, rerr := os.ReadFile(p)
		if rerr != nil || len(data) == 0 {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(data, &doc) != nil {
			continue
		}
		layers = append(layers, layer{paths.Layer(p), sectionLists(filename, doc)})
	}
	out := map[string][]string{}
	for key, list := range sectionLists(filename, merged) {
		origins := make([]string, len(list))
		for i, entry := range list {
			for _, l := range layers {
				if containsValue(l.lists[key], entry) {
					origins[i] = l.name
					break
				}
			}
		}
		out[key] = origins
	}
	return out, nil
}

// sectionLists extracts the origin-tracked lists of a decoded document.
func sectionLists(filename string, doc map[string]any) map[string][]any {
	out := map[string][]any{}
	switch filename {
	case "permissions.json":
		p, _ := doc["permissions"].(map[string]any)
		for _, tier := range []string{"allow", "ask", "deny"} {
			l, _ := p[tier].([]any)
			out["permissions."+tier] = l
		}
	case "hooks.json":
		h, _ := doc["hooks"].(map[string]any)
		for ev, v := range h {
			l, _ := v.([]any)
			out["hooks."+ev] = l
		}
	}
	return out
}

func containsValue(list []any, v any) bool {
	for _, e := range list {
		if reflect.DeepEqual(e, v) {
			return true
		}
	}
	return false
}

// validateSectionPut refuses a permissions or hooks document the runtime would
// silently degrade: a rule that does not compile, an unknown defaultMode, a
// hook matcher that is not a regexp, a command entry without a command.
// Returns "" when the document is acceptable (or the section is not checked).
func validateSectionPut(name string, data any) string {
	if name != "permissions" && name != "hooks" {
		return ""
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err.Error()
	}
	if name == "hooks" {
		if err := hooks.Validate(raw); err != nil {
			return err.Error()
		}
		return ""
	}
	var doc struct {
		Permissions struct {
			DefaultMode string             `json:"defaultMode"`
			Allow       []permissions.Rule `json:"allow"`
			Ask         []permissions.Rule `json:"ask"`
			Deny        []permissions.Rule `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "permissions: " + err.Error()
	}
	if m := doc.Permissions.DefaultMode; m != "" {
		if _, ok := permissions.ParseModeStrict(m); !ok {
			return fmt.Sprintf("defaultMode %q is not one of default, acceptEdits, plan, auto, dontAsk, bypassPermissions", m)
		}
	}
	for tier, rules := range map[string][]permissions.Rule{
		"allow": doc.Permissions.Allow, "ask": doc.Permissions.Ask, "deny": doc.Permissions.Deny,
	} {
		for _, r := range rules {
			if err := r.Validate(); err != nil {
				pattern := r.Rule
				if r.Regex != "" {
					pattern = r.Regex
				}
				return fmt.Sprintf("%s rule %q: %v", tier, pattern, err)
			}
		}
	}
	return ""
}
