// media.go — keeps the images and audio a tool returned as files of the
// user-facing session, so the result carries a reference instead of base64.
package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/blouargant/omnis/core/toolmedia"
	"github.com/blouargant/omnis/internal/paths"
)

// MaxMediaBytes is the largest image or audio block kept; bigger ones are
// dropped with a note.
const MaxMediaBytes = 20 << 20

var unsafeNameChars = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// sanitiseName reduces s to a safe path component, injectively: when
// sanitising changes s (or it starts with "_", which is reserved for the
// generated names below) the first 8 hex chars of its SHA-256 are appended, so
// "a/b" and "a_b" never share a name.
func sanitiseName(s string) string {
	clean := unsafeNameChars.ReplaceAllString(s, "_")
	if clean == s && !strings.HasPrefix(s, "_") {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return clean + "-" + hex.EncodeToString(sum[:4])
}

var callSeq atomic.Uint64

// uniqueCallID names a call that has no id.
func uniqueCallID() string {
	return fmt.Sprintf("_nocall%d-%d", time.Now().UnixNano(), callSeq.Add(1))
}

// MediaDir is the directory holding the media a session's tool calls
// produced. The writer (Run) and the server's route both use it.
func MediaDir(sessionID string) string {
	name := "_unattributed"
	if sessionID != "" {
		name = sanitiseName(sessionID)
	}
	return filepath.Join(paths.UploadsDir(), name, "mcp-media")
}

// mediaExt maps a MIME type to a file extension.
func mediaExt(mimeType string) string {
	switch mimeType {
	case "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpg"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "wav"
	case "audio/mpeg", "audio/mp3":
		return "mp3"
	case "audio/ogg":
		return "ogg"
	}
	return "bin"
}

// mediaStore writes the media of one tool call under the session's media
// directory and collects the references.
type mediaStore struct {
	dir    string
	callID string
	refs   []toolmedia.MediaRef
}

// newMediaStore targets <uploads>/<session>/mcp-media for one call.
func newMediaStore(sessionID, callID string) *mediaStore {
	if callID == "" {
		callID = uniqueCallID()
	}
	return &mediaStore{dir: MediaDir(sessionID), callID: sanitiseName(callID)}
}

// save stores one block and returns its output line. A write failure or an
// oversized block yields a "not kept" line and no reference.
func (m *mediaStore) save(kind string, index int, mimeType string, data []byte) string {
	label := mimeType
	if label == "" {
		label = "unknown type"
	}
	if len(data) > MaxMediaBytes {
		return fmt.Sprintf("[%s %d: not kept, %.1f MB > 20 MB]", kind, index, float64(len(data))/(1024*1024))
	}
	file := fmt.Sprintf("%s-%s-%d.%s", m.callID, kind, index, mediaExt(mimeType))
	path := filepath.Join(m.dir, file)
	if err := os.MkdirAll(m.dir, 0o755); err == nil {
		err = os.WriteFile(path, data, 0o644)
		if err != nil {
			return fmt.Sprintf("[%s %d: %s, not kept: %v]", kind, index, label, err)
		}
	} else {
		return fmt.Sprintf("[%s %d: %s, not kept: %v]", kind, index, label, err)
	}
	m.refs = append(m.refs, toolmedia.MediaRef{
		Kind: kind, MIME: mimeType, File: file, Path: path, Bytes: int64(len(data)), Index: index,
	})
	return fmt.Sprintf("[%s %d: %s, %s, saved to %s]", kind, index, label, formatSize(len(data)), path)
}
