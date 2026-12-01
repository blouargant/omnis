// Package toolmedia is the shared vocabulary for images and audio a tool
// returned: the reference a tool puts in its result map under Key, pointing
// at a file kept on disk. It is a leaf package (standard library only) so the
// tool layer, the model layer, compression and the server can all import it.
package toolmedia

import "encoding/json"

// Key is the result-map key holding the []MediaRef.
const Key = "media"

// UIKey is the result-map key holding an MCP Apps view reference (the UI a
// tool call shows in the web UI). It is for the host only: the model layer
// strips it from what the model receives.
const UIKey = "ui"

// MediaRef points at one image or audio block a tool returned.
type MediaRef struct {
	Kind  string `json:"kind"` // "image" or "audio"
	MIME  string `json:"mime"`
	File  string `json:"file"` // file name inside the session's media directory
	Path  string `json:"path"` // absolute path
	Bytes int64  `json:"bytes"`
	Index int    `json:"index"` // 1-based position among blocks of the same kind
}

// Refs reads the media references of a tool response. It accepts a
// []MediaRef (a live result) or the []any of maps a JSON round trip produces;
// anything else yields nil.
func Refs(response map[string]any) []MediaRef {
	switch v := response[Key].(type) {
	case []MediaRef:
		return v
	case []any:
		var out []MediaRef
		for _, item := range v {
			raw, err := json.Marshal(item)
			if err != nil {
				continue
			}
			var r MediaRef
			if json.Unmarshal(raw, &r) != nil || r.Path == "" {
				continue
			}
			out = append(out, r)
		}
		return out
	}
	return nil
}
