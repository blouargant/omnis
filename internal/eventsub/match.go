package eventsub

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Matches reports whether an event's data passes a subscription's client-side
// filter. Each key of match is a dot path into the JSON object; the value found
// there, in string form (a JSON string's text, any other value's compact JSON),
// must equal one of the allowed values. Every path must match. An empty match
// accepts anything.
func Matches(data json.RawMessage, match map[string][]string) bool {
	if len(match) == 0 {
		return true
	}
	var root any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return false
	}
	for path, allowed := range match {
		v, ok := lookupPath(root, path)
		if !ok {
			return false
		}
		s := stringForm(v)
		found := false
		for _, a := range allowed {
			if a == s {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func lookupPath(v any, path string) (any, bool) {
	for _, part := range strings.Split(path, ".") {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = obj[part]; !ok {
			return nil, false
		}
	}
	return v, true
}

func stringForm(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
