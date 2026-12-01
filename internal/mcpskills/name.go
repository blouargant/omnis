// Package mcpskills keeps a verified, per-server copy of the skills an MCP
// server publishes (io.modelcontextprotocol/skills) under
// $OMNIS_HOME/cache/mcp-skills/<server>/<local-name>/.
package mcpskills

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/blouargant/omnis/internal/paths"
)

// maxNameLen is ADK's limit on a skill name.
const maxNameLen = 64

// sanitize lowercases s, maps every character outside [a-z0-9-] to '-',
// collapses runs of '-' and trims them from both ends.
func sanitize(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// LocalName is the name a server skill gets in omnis: "<server>-<name>",
// sanitised to ADK's skill-name alphabet; over 64 characters it is cut to 57
// and suffixed with "-" + the first 6 hex of the SHA-256 of the full name.
func LocalName(server, name string) string {
	full := sanitize(server + "-" + name)
	if len(full) <= maxNameLen {
		return full
	}
	sum := sha256.Sum256([]byte(full))
	// Trim a cut that ends on '-', or the suffix would double it.
	return strings.TrimRight(full[:57], "-") + "-" + hex.EncodeToString(sum[:])[:6]
}

// CacheRoot is the directory holding every server's skill cache.
func CacheRoot() string {
	return filepath.Join(paths.ConfigWriteDir(), "cache", "mcp-skills")
}

// ServerDir is the cache directory of one server's skills.
func ServerDir(server string) string {
	s := sanitize(server)
	if s == "" {
		s = "_"
	}
	return filepath.Join(CacheRoot(), s)
}
