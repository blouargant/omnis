package skills

import (
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

// ── hiding local skills ──────────────────────────────────────────────────

const defaultHideCacheTTL = 2 * time.Second

// hideCacheTTL bounds how often HideFunc is read: the skill source opens the
// filesystem once per skill on every model request.
var hideCacheTTL = defaultHideCacheTTL

// hiddenNames is the static Hide list plus HideFunc's latest answer.
type hiddenNames struct {
	static map[string]bool
	fn     func() []string

	mu   sync.Mutex
	at   time.Time
	last map[string]bool
}

func newHidingSkillsFS(base fs.FS, hide []string, fn func() []string, onHidden func(string)) fs.FS {
	h := &hiddenNames{static: map[string]bool{}, fn: fn}
	for _, n := range hide {
		if n = strings.TrimSpace(n); n != "" {
			h.static[n] = true
		}
	}
	return filteredSkillsFS{base: base, keep: func(n string) bool { return !h.has(n) }, onDrop: onHidden}
}

func (h *hiddenNames) has(name string) bool {
	if h.static[name] {
		return true
	}
	if h.fn == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil || time.Since(h.at) >= hideCacheTTL {
		set := map[string]bool{}
		for _, n := range h.fn() {
			if n = strings.TrimSpace(n); n != "" {
				set[n] = true
			}
		}
		h.last, h.at = set, time.Now()
	}
	return h.last[name]
}

// ── extra (per-agent) skill directories ──────────────────────────────────

// newLazyMultiDirSkillsFS is newMultiDirSkillsFS without the existence check:
// an extra dir may be created, and filled, after the toolset is built.
func newLazyMultiDirSkillsFS(dirs []string) fs.FS {
	var bases []fs.FS
	for _, d := range dirs {
		if d != "" {
			bases = append(bases, os.DirFS(d))
		}
	}
	return multiDirSkillsFS{bases: bases}
}

// layeredSkillsFS serves the local skills, then the extra dirs' skills whose
// name no local skill visible here has. Entries of the extra layer starting
// with "." (a sync's temp dirs) are ignored.
type layeredSkillsFS struct {
	local, extra fs.FS
	logged       sync.Map // name → struct{}: shadowed extra skills already logged
}

func isSkillDir(f fs.FS, name string) bool {
	st, err := fs.Stat(f, name)
	return err == nil && st.IsDir()
}

func (l *layeredSkillsFS) inExtra(name string) bool {
	return !strings.HasPrefix(name, ".") && isSkillDir(l.extra, name)
}

// fromExtra reports whether the named skill is served by an extra dir.
func (l *layeredSkillsFS) fromExtra(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || !fs.ValidPath(name) {
		return false
	}
	return !isSkillDir(l.local, name) && l.inExtra(name)
}

func (l *layeredSkillsFS) Open(name string) (fs.File, error) {
	clean := path.Clean(name)
	if clean == "." {
		return &layeredRoot{fs: l}, nil
	}
	top := clean
	if i := strings.IndexByte(clean, '/'); i >= 0 {
		top = clean[:i]
	}
	if isSkillDir(l.local, top) {
		return l.local.Open(clean)
	}
	if l.inExtra(top) {
		return l.extra.Open(clean)
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// layeredRoot lists the local skills and the unshadowed extra ones;
// fs.ReadDir (which ADK's source uses) sorts the result by name, so the
// listing — and the prompt it feeds — is deterministic.
type layeredRoot struct {
	fs      *layeredSkillsFS
	entries []fs.DirEntry
	pos     int
	loaded  bool
}

func (d *layeredRoot) Stat() (fs.FileInfo, error) { return syntheticDirInfo("."), nil }
func (d *layeredRoot) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: ".", Err: fs.ErrInvalid}
}
func (d *layeredRoot) Close() error { return nil }

func (d *layeredRoot) ReadDir(n int) ([]fs.DirEntry, error) {
	if !d.loaded {
		seen := map[string]bool{}
		local, _ := fs.ReadDir(d.fs.local, ".")
		for _, e := range local {
			if e.IsDir() && !seen[e.Name()] {
				seen[e.Name()] = true
				d.entries = append(d.entries, e)
			}
		}
		extra, _ := fs.ReadDir(d.fs.extra, ".")
		for _, e := range extra {
			name := e.Name()
			if !e.IsDir() || strings.HasPrefix(name, ".") {
				continue
			}
			if seen[name] {
				if _, done := d.fs.logged.LoadOrStore(name, struct{}{}); !done {
					log.Printf("skills: MCP server skill %q is shadowed by a local skill of the same name", name)
				}
				continue
			}
			seen[name] = true
			d.entries = append(d.entries, e)
		}
		d.loaded = true
	}
	if n <= 0 {
		return d.entries[d.pos:], nil
	}
	if d.pos >= len(d.entries) {
		return nil, io.EOF
	}
	end := min(d.pos+n, len(d.entries))
	res := d.entries[d.pos:end]
	d.pos = end
	return res, nil
}
