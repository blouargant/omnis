package permissions

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// One reloader is built per squad, all loading the same files at the same
// moment: the same message from them is logged once.
var removedLog struct {
	sync.Mutex
	msg string
	at  time.Time
}

func logRemovedOnce(msg string) {
	removedLog.Lock()
	defer removedLog.Unlock()
	if msg == removedLog.msg && time.Since(removedLog.at) < 5*time.Second {
		return
	}
	removedLog.msg, removedLog.at = msg, time.Now()
	log.Print(msg)
}

// RemovedBaseDenies lists (quoted patterns) the base layer's deny rules that
// merged no longer holds — a higher layer's deny_removed tombstone dropped
// them. The base is the lowest (shipped) layer. Tombstones written by the old
// Settings editor were inert at runtime before the runtime honoured them, so
// the reloader logs these on each load to make that visible.
func RemovedBaseDenies(base, merged *Config) []string {
	if base == nil || merged == nil {
		return nil
	}
	have := make(map[string]bool, len(merged.Permissions.Deny))
	for _, r := range merged.Permissions.Deny {
		have[r.identity()] = true
	}
	var out []string
	for _, r := range base.Permissions.Deny {
		if have[r.identity()] {
			continue
		}
		p := r.Rule
		if r.Regex != "" {
			p = "/" + r.Regex + "/"
		}
		out = append(out, strconv.Quote(p))
	}
	return out
}

// Reloader serves a periodically refreshed Config snapshot. It composes a base
// file with optional overlay paths (e.g. the user-owned permissions.json) plus
// an explicit in-memory overlay. mtime polling is used instead of fsnotify so
// it works on every filesystem with no extra dependencies.
//
// On load, any tracked file still in the old (regex-tier) format is converted
// to the new nomenclature and rewritten in place, once, after a .bak backup is
// taken. The in-memory snapshot is always the converted form regardless of
// whether the rewrite succeeds, so behavior is correct even on a read-only base.
type Reloader struct {
	basePath       string
	overlayPaths   []string
	staticOverlays []*Config // appended after files

	interval time.Duration

	rules    atomic.Pointer[Config]
	mtimes   map[string]time.Time
	mtimesMu sync.Mutex
	upgraded map[string]bool
	onChange []func()
}

// NewReloader builds a Reloader. basePath is the canonical permissions.json;
// overlayPaths are merged in order after the base (missing files tolerated);
// staticOverlays are non-file rule sets appended last. The first Refresh runs
// synchronously so a snapshot is ready before Start returns.
func NewReloader(basePath string, overlayPaths []string, staticOverlays []*Config) *Reloader {
	r := &Reloader{
		basePath:       basePath,
		overlayPaths:   overlayPaths,
		staticOverlays: staticOverlays,
		interval:       3 * time.Second,
		mtimes:         map[string]time.Time{},
		upgraded:       map[string]bool{},
	}
	_ = r.Refresh()
	return r
}

// SetInterval overrides the polling period.
func (r *Reloader) SetInterval(d time.Duration) {
	if d > 0 {
		r.interval = d
	}
}

// OnChange registers a callback fired whenever the rule set is swapped.
func (r *Reloader) OnChange(fn func()) { r.onChange = append(r.onChange, fn) }

// Snapshot returns the current Config. Safe for concurrent use.
func (r *Reloader) Snapshot() *Config {
	if v := r.rules.Load(); v != nil {
		return v
	}
	return &Config{}
}

// Refresh forces an immediate reload regardless of mtime.
func (r *Reloader) Refresh() error {
	return r.reload(true)
}

// Start launches the polling loop. Cancel the context to stop.
func (r *Reloader) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(r.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = r.reload(false)
			}
		}
	}()
}

// reload re-reads base + overlays if mtimes changed (or force=true) and
// publishes the merged Config atomically.
func (r *Reloader) reload(force bool) error {
	changed := force || r.detectChange()
	if !changed {
		return nil
	}

	r.upgradeIfLegacy(r.basePath)
	base, err := Load(r.basePath)
	if err != nil {
		base = &Config{}
	}
	var overlays []*Config
	for _, p := range r.overlayPaths {
		r.upgradeIfLegacy(p)
		ov, oerr := Load(p)
		if oerr == nil && ov != nil {
			overlays = append(overlays, ov)
		} else if oerr != nil && !os.IsNotExist(oerr) && err == nil {
			err = oerr
		}
	}
	// A skill's permissions.json adds rules; it never changes the session's
	// mode (it would otherwise win as the highest overlay).
	for _, so := range r.staticOverlays {
		if so == nil {
			continue
		}
		rulesOnly := *so
		rulesOnly.Permissions.DefaultMode, rulesOnly.Permissions.ModeSet = ModeDefault, false
		// …nor removes a config layer's rules.
		rulesOnly.Permissions.AllowRemoved, rulesOnly.Permissions.AskRemoved, rulesOnly.Permissions.DenyRemoved = nil, nil, nil
		overlays = append(overlays, &rulesOnly)
	}

	merged := Merge(base, overlays...)
	if gone := RemovedBaseDenies(base, merged); len(gone) > 0 {
		logRemovedOnce(fmt.Sprintf("permissions: shipped deny rules removed by a higher layer (%s): %s",
			r.basePath, strings.Join(gone, ", ")))
	}
	r.rules.Store(merged)
	for _, fn := range r.onChange {
		fn()
	}
	if err != nil {
		return fmt.Errorf("reload (partial): %w", err)
	}
	return nil
}

// upgradeIfLegacy rewrites an old-format file in the new nomenclature, once,
// keeping a .bak backup. Best-effort: read/write errors are ignored (Load still
// converts in memory).
func (r *Reloader) upgradeIfLegacy(path string) {
	if path == "" {
		return
	}
	r.mtimesMu.Lock()
	done := r.upgraded[path]
	r.mtimesMu.Unlock()
	if done {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil || !isLegacyFormat(data) {
		r.mtimesMu.Lock()
		r.upgraded[path] = true
		r.mtimesMu.Unlock()
		return
	}
	legacy, perr := parseLegacy(data)
	if perr != nil {
		return
	}
	cfg, _ := ConvertLegacy(legacy)
	_ = os.WriteFile(path+".bak", data, 0o644)
	if werr := writeConfigAtomic(path, cfg); werr == nil {
		fmt.Fprintf(os.Stderr, "permissions: upgraded %s to the new nomenclature (backup at %s.bak)\n", path, path)
	}
	r.mtimesMu.Lock()
	r.upgraded[path] = true
	r.mtimesMu.Unlock()
}

// detectChange returns true when any tracked file's mtime changed.
func (r *Reloader) detectChange() bool {
	r.mtimesMu.Lock()
	defer r.mtimesMu.Unlock()

	paths := append([]string{r.basePath}, r.overlayPaths...)
	changed := false
	for _, p := range paths {
		info, err := os.Stat(p)
		var mt time.Time
		if err == nil {
			mt = info.ModTime()
		}
		if prev, ok := r.mtimes[p]; !ok || !prev.Equal(mt) {
			r.mtimes[p] = mt
			changed = true
		}
	}
	return changed
}
