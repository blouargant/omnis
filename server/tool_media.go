package main

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/internal/mcp"
)

// toolMediaName is the only shape a media file name may have (the MCP media
// writer's <call>-<kind>-<index>.<ext>, sanitised).
var toolMediaName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// toolMediaTypes maps the extensions the MCP media writer produces to the
// content type served. Anything else is not served.
var toolMediaTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".wav":  "audio/wav",
	".mp3":  "audio/mpeg",
	".ogg":  "audio/ogg",
	".bin":  "application/octet-stream",
}

// handleToolMedia serves GET /api/sessions/:id/media/:file — one image or
// audio file an MCP tool returned in this session, from mcp.MediaDir(id).
// Every refusal is a 404 so the route confirms nothing about the disk.
func handleToolMedia(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		if _, ok := d.Registry.Get(id); !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
		path, ok := resolveToolMedia(id, c.Param("file"))
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "media not found"})
			return
		}
		ctype, known := toolMediaTypes[strings.ToLower(filepath.Ext(path))]
		if !known {
			c.JSON(http.StatusNotFound, gin.H{"error": "media not found"})
			return
		}
		c.Header("Content-Type", ctype)
		c.Header("Cache-Control", "private, max-age=300")
		// The bytes come from a tool: never sniffed into another type, and
		// inert if opened directly (an SVG or HTML payload runs nothing).
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
		c.File(path)
	}
}

// resolveToolMedia returns the path of file inside the session's media
// directory, or false when the name is malformed or resolves (symlinks
// included) outside it, or is not a regular file.
func resolveToolMedia(sessionID, file string) (string, bool) {
	if !toolMediaName.MatchString(file) || strings.Contains(file, "..") {
		return "", false
	}
	dir, err := filepath.EvalSymlinks(mcp.MediaDir(sessionID))
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.Clean(file)))
	if err != nil {
		return "", false
	}
	if filepath.Dir(real) != dir {
		return "", false
	}
	st, err := os.Stat(real)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return real, true
}
