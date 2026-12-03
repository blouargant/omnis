package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/hooks"
	"github.com/blouargant/omnis/internal/paths"
)

// attachOrigins adds the "origins" sidecar to a parsed GET/PUT response of the
// permissions or hooks section (a failure just leaves it out).
func attachOrigins(resp map[string]any, name string) {
	if name != "permissions" && name != "hooks" {
		return
	}
	fname, ok := configedit.FileNameForSection(name)
	if !ok {
		return
	}
	if origins, err := sectionOrigins(fname); err == nil {
		resp["origins"] = origins
	}
}

// sectionOrigins reports, for each list of the merged permissions or hooks
// document, the layer ("system" | "user" | "local") each entry comes from,
// keyed by the entry's canonical JSON (see canonicalJSON — byte-identical to
// the web models' canonical()). Keys are "permissions.allow|ask|deny" and
// "hooks.<Event>". Layers are walked low → high: a layer's entries are added
// when absent, then its tombstones drop the entries they name, so an entry
// tombstoned then re-added by a higher layer reports that layer. Only entries
// of the merged list are reported; an entry absent from the map is the
// client's own (it reads as "user").
func sectionOrigins(filename string) (map[string]map[string]string, error) {
	merged, _, err := configedit.LoadMergedSection(filename)
	if err != nil {
		return nil, err
	}
	acc := map[string]map[string]string{}
	for _, p := range paths.ConfigLayers(filename) {
		data, rerr := os.ReadFile(p)
		if rerr != nil || len(data) == 0 {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(data, &doc) != nil {
			continue
		}
		layer := paths.Layer(p)
		for key, list := range sectionLists(filename, doc) {
			m := acc[key]
			if m == nil {
				m = map[string]string{}
				acc[key] = m
			}
			for _, e := range list {
				k := canonicalJSON(e)
				if _, ok := m[k]; !ok {
					m[k] = layer
				}
			}
		}
		for key, removed := range sectionTombstones(filename, doc) {
			if removed == nil { // a whole hooks event
				delete(acc, key)
				continue
			}
			for _, e := range removed {
				delete(acc[key], canonicalJSON(e))
			}
		}
	}
	out := map[string]map[string]string{}
	for key, list := range sectionLists(filename, merged) {
		m := map[string]string{}
		for _, e := range list {
			k := canonicalJSON(e)
			if l, ok := acc[key][k]; ok {
				m[k] = l
			}
		}
		out[key] = m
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

// sectionTombstones extracts a layer's tombstones per origin-tracked list: the
// removed entries, or a nil slice for a whole hooks event (hooks_removed).
func sectionTombstones(filename string, doc map[string]any) map[string][]any {
	out := map[string][]any{}
	switch filename {
	case "permissions.json":
		p, _ := doc["permissions"].(map[string]any)
		for _, tier := range []string{"allow", "ask", "deny"} {
			if l, ok := p[tier+"_removed"].([]any); ok {
				out["permissions."+tier] = l
			}
		}
	case "hooks.json":
		if l, ok := doc["hooks_removed"].([]any); ok {
			for _, ev := range l {
				if s, ok := ev.(string); ok {
					out["hooks."+s] = nil
				}
			}
		}
		if m, ok := doc["hook_matchers_removed"].(map[string]any); ok {
			for ev, v := range m {
				if _, whole := out["hooks."+ev]; whole {
					continue
				}
				if l, ok := v.([]any); ok {
					out["hooks."+ev] = l
				}
			}
		}
	}
	return out
}

// canonicalJSON is the sorted-key JSON of a decoded JSON value, byte-identical
// to web/settings/permissions-model.js canonical() (JSON.stringify of
// primitives, keys sorted by UTF-16 code units, no spaces). Pinned by
// TestCanonicalJSONMatchesWebModel.
func canonicalJSON(v any) string {
	var b strings.Builder
	writeCanonical(&b, v)
	return b.String()
}

func writeCanonical(b *strings.Builder, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeJSString(b, x)
	case float64:
		b.WriteString(jsNumber(x))
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			b.WriteString(x.String())
		} else {
			b.WriteString(jsNumber(f))
		}
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonical(b, e)
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return utf16Less(keys[i], keys[j]) })
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSString(b, k)
			b.WriteByte(':')
			writeCanonical(b, x[k])
		}
		b.WriteByte('}')
	default:
		// Not a decoded JSON value: fall back on its own encoding.
		raw, _ := json.Marshal(x)
		var d any
		if json.Unmarshal(raw, &d) == nil {
			writeCanonical(b, d)
			return
		}
		b.Write(raw)
	}
}

// jsNumber formats a float the way JSON.stringify does (encoding/json follows
// the same ES6 number-to-string rules; NaN/Inf are "null" in JS).
func jsNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return string(raw)
}

// writeJSString quotes s exactly like JSON.stringify: only '"', '\\' and
// control characters are escaped; '<', '>', '&', U+2028/2029 stay literal.
func writeJSString(b *strings.Builder, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hex[r>>4])
				b.WriteByte(hex[r&0xf])
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// utf16Less orders strings by UTF-16 code units, as Array.prototype.sort does.
func utf16Less(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

// validateSectionPut refuses a permissions or hooks document the runtime would
// silently degrade: a rule that does not compile, an unknown defaultMode, a
// hook matcher that is not a regexp, a command entry without a command, or a
// tombstone of the wrong shape (typed on a JSON page). Returns "" when the
// document is acceptable (or the section is not checked).
func validateSectionPut(name string, data any) string {
	if name != "permissions" && name != "hooks" {
		return ""
	}
	if name == "hooks" {
		if msg := validateHookTombstones(data); msg != "" {
			return msg
		}
	} else if msg := validatePermissionTombstones(data); msg != "" {
		return msg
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
	tiers := []struct {
		name  string
		rules []permissions.Rule
	}{{"allow", doc.Permissions.Allow}, {"ask", doc.Permissions.Ask}, {"deny", doc.Permissions.Deny}}
	for _, tier := range tiers {
		for _, r := range tier.rules {
			if err := r.Validate(); err != nil {
				pattern := r.Rule
				if r.Regex != "" {
					pattern = r.Regex
				}
				return fmt.Sprintf("%s rule %q: %v", tier.name, pattern, err)
			}
		}
	}
	return ""
}

// validatePermissionTombstones: each permissions.<tier>_removed must be a list.
func validatePermissionTombstones(data any) string {
	doc, _ := data.(map[string]any)
	p, _ := doc["permissions"].(map[string]any)
	for _, tier := range []string{"allow", "ask", "deny"} {
		key := tier + "_removed"
		v, ok := p[key]
		if !ok || v == nil {
			continue
		}
		if _, isList := v.([]any); !isList {
			return fmt.Sprintf("permissions.%s must be a list of rules", key)
		}
	}
	return ""
}

// validateHookTombstones: hooks_removed must be a list of event names and
// hook_matchers_removed an object of lists of matcher entries.
func validateHookTombstones(data any) string {
	doc, _ := data.(map[string]any)
	if v, ok := doc["hooks_removed"]; ok && v != nil {
		l, isList := v.([]any)
		if !isList {
			return "hooks_removed must be a list of event names"
		}
		for _, e := range l {
			if _, isStr := e.(string); !isStr {
				return "hooks_removed must be a list of event names"
			}
		}
	}
	if v, ok := doc["hook_matchers_removed"]; ok && v != nil {
		m, isObj := v.(map[string]any)
		if !isObj {
			return "hook_matchers_removed must be an object of lists of hook entries"
		}
		for ev, lv := range m {
			l, isList := lv.([]any)
			if !isList {
				return fmt.Sprintf("hook_matchers_removed.%s must be a list of hook entries", ev)
			}
			for _, e := range l {
				if _, isEntry := e.(map[string]any); !isEntry {
					return fmt.Sprintf("hook_matchers_removed.%s must be a list of hook entries", ev)
				}
			}
		}
	}
	return ""
}
