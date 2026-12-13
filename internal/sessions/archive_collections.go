package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/blouargant/omnis/internal/collectionctx"
)

// ErrArchivedName is returned when a name is already held by an archived
// collection: reusing it would make restoring ambiguous.
var ErrArchivedName = errors.New("an archived collection has that name: restore it")

// ArchivedCollection is one archived collection: its name, when it was
// archived and the settings it carried (restored with it). Its instructions
// and memory stay on disk under <root>/archive/collections/<name>/.
type ArchivedCollection struct {
	Name       string    `json:"name"`
	ArchivedAt time.Time `json:"archived_at"`
	Color      string    `json:"color,omitempty"`
	Icon       string    `json:"icon,omitempty"`
	Squad      string    `json:"squad,omitempty"`
	Cwd        string    `json:"cwd,omitempty"`
	// MCPEnvironments are the collection's connector bindings, kept while archived.
	MCPEnvironments map[string]string `json:"mcp_environments,omitempty"`
	// MCPServers is the collection's MCP server list, kept while archived.
	MCPServers []string `json:"mcp_servers,omitempty"`
}

type archiveFile struct {
	Collections []ArchivedCollection `json:"collections"`
}

// ArchivePath returns the on-disk path of the archived collections list.
func (c *Collections) ArchivePath() string {
	return filepath.Join(c.root, "archive", "archive.json")
}

func (c *Collections) archiveStore() *collectionctx.Store {
	return collectionctx.In(filepath.Join(c.root, "archive"))
}

func archivedIndex(es []ArchivedCollection, name string) int {
	for i, e := range es {
		if strings.EqualFold(e.Name, name) {
			return i
		}
	}
	return -1
}

// loadArchiveLocked reads archive.json (missing ⇒ empty). collectionsMu held.
func (c *Collections) loadArchiveLocked() (archiveFile, error) {
	data, err := os.ReadFile(c.ArchivePath())
	if err != nil {
		if os.IsNotExist(err) {
			return archiveFile{}, nil
		}
		return archiveFile{}, err
	}
	if len(data) == 0 {
		return archiveFile{}, nil
	}
	var f archiveFile
	if err := json.Unmarshal(data, &f); err != nil {
		return archiveFile{}, err
	}
	return f, nil
}

// saveArchiveLocked writes archive.json atomically. collectionsMu held.
func (c *Collections) saveArchiveLocked(f archiveFile) error {
	dir := filepath.Dir(c.ArchivePath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "archive_*.json.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, c.ArchivePath()); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// isArchivedLocked reports whether an archived collection has that name.
func (c *Collections) isArchivedLocked(name string) (bool, error) {
	af, err := c.loadArchiveLocked()
	if err != nil {
		return false, err
	}
	return archivedIndex(af.Collections, name) >= 0, nil
}

// moveDir renames src to dst, creating dst's parent. A missing src is fine;
// an existing dst is an error (nothing is ever overwritten).
func moveDir(src, dst string) error {
	if src == "" || dst == "" {
		return nil
	}
	if _, err := os.Stat(src); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%s already exists", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// removeActiveLocked drops canon and its colour/icon/profile from f.
func removeActive(f *collectionsFile, canon string) {
	i := indexOfFold(f.Collections, canon)
	if i < 0 {
		return
	}
	k := f.Collections[i]
	delete(f.Colors, k)
	delete(f.Icons, k)
	delete(f.Profiles, k)
	f.Collections = append(f.Collections[:i:i], f.Collections[i+1:]...)
}

// ArchiveCollection moves a collection out of the active list into the
// archive, taking its colour, icon, profile and prose directory with it.
// Order: archive entry, directory, then collections.json, so an interruption
// leaves the name in both files and RepairArchive finishes the job.
func (c *Collections) ArchiveCollection(name string) (ArchivedCollection, error) {
	name = strings.TrimSpace(name)
	if NormalizeCollectionName(name) == "" {
		return ArchivedCollection{}, errors.New("the General collection cannot be archived")
	}
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return ArchivedCollection{}, err
	}
	i := indexOfFold(f.Collections, name)
	if i < 0 {
		return ArchivedCollection{}, os.ErrNotExist
	}
	canon := f.Collections[i]
	p := f.Profiles[canon]
	e := ArchivedCollection{
		Name: canon, ArchivedAt: time.Now().UTC(),
		Color: f.Colors[canon], Icon: f.Icons[canon], Squad: p.Squad, Cwd: p.Cwd,
		MCPEnvironments: copyBindings(p.MCPEnvironments),
		MCPServers:      copyServers(p.MCPServers),
	}
	af, err := c.loadArchiveLocked()
	if err != nil {
		return ArchivedCollection{}, err
	}
	prevArchive := append([]ArchivedCollection(nil), af.Collections...)
	if dst := c.archiveStore().Dir(canon); dst != "" {
		if _, err := os.Stat(dst); err == nil {
			return ArchivedCollection{}, fmt.Errorf("%s already exists", dst)
		}
	}
	if j := archivedIndex(af.Collections, canon); j >= 0 {
		af.Collections[j] = e
	} else {
		af.Collections = append(af.Collections, e)
	}
	if err := c.saveArchiveLocked(af); err != nil {
		return ArchivedCollection{}, err
	}
	if err := moveDir(collectionctx.In(c.root).Dir(canon), c.archiveStore().Dir(canon)); err != nil {
		// Put the archive list back so the half-written entry does not linger.
		af.Collections = prevArchive
		if rerr := c.saveArchiveLocked(af); rerr != nil {
			log.Printf("sessions: restoring archive.json after failed archive of %q: %v", canon, rerr)
		}
		return ArchivedCollection{}, err
	}
	removeActive(&f, canon)
	if err := c.saveFileLocked(f); err != nil {
		return ArchivedCollection{}, err
	}
	return e, nil
}

// RestoreCollection brings an archived collection back to the end of the
// active list with its settings and prose directory.
func (c *Collections) RestoreCollection(name string) error {
	name = strings.TrimSpace(name)
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	af, err := c.loadArchiveLocked()
	if err != nil {
		return err
	}
	j := archivedIndex(af.Collections, name)
	if j < 0 {
		return os.ErrNotExist
	}
	e := af.Collections[j]
	f, err := c.loadFileLocked()
	if err != nil {
		return err
	}
	if indexOfFold(f.Collections, e.Name) >= 0 {
		return fmt.Errorf("collection %q already exists", e.Name)
	}
	if err := moveDir(c.archiveStore().Dir(e.Name), collectionctx.In(c.root).Dir(e.Name)); err != nil {
		return err
	}
	f.Collections = append(f.Collections, e.Name)
	if e.Color != "" {
		if f.Colors == nil {
			f.Colors = map[string]string{}
		}
		f.Colors[e.Name] = e.Color
	}
	if e.Icon != "" {
		if f.Icons == nil {
			f.Icons = map[string]string{}
		}
		f.Icons[e.Name] = e.Icon
	}
	if cp := (collectionProfile{Squad: e.Squad, Cwd: e.Cwd, MCPEnvironments: copyBindings(e.MCPEnvironments), MCPServers: copyServers(e.MCPServers)}); !cp.isZero() {
		if f.Profiles == nil {
			f.Profiles = map[string]collectionProfile{}
		}
		f.Profiles[e.Name] = cp
	}
	if err := c.saveFileLocked(f); err != nil {
		return err
	}
	af.Collections = append(af.Collections[:j:j], af.Collections[j+1:]...)
	return c.saveArchiveLocked(af)
}

// DeleteArchivedCollection removes an archived collection for good: its entry,
// then its directory.
func (c *Collections) DeleteArchivedCollection(name string) error {
	name = strings.TrimSpace(name)
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	af, err := c.loadArchiveLocked()
	if err != nil {
		return err
	}
	j := archivedIndex(af.Collections, name)
	if j < 0 {
		return os.ErrNotExist
	}
	e := af.Collections[j]
	af.Collections = append(af.Collections[:j:j], af.Collections[j+1:]...)
	if err := c.saveArchiveLocked(af); err != nil {
		return err
	}
	if dir := c.archiveStore().Dir(e.Name); dir != "" {
		if err := os.RemoveAll(dir); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// ListArchivedCollections lists archived collections, most recent first.
func (c *Collections) ListArchivedCollections() ([]ArchivedCollection, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	af, err := c.loadArchiveLocked()
	if err != nil {
		return nil, err
	}
	out := append([]ArchivedCollection(nil), af.Collections...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ArchivedAt.After(out[j].ArchivedAt) })
	return out, nil
}

// CollectionStatus is "general" (blank or General), "active", "archived" or
// "deleted" (named nowhere). Case-insensitive.
func (c *Collections) CollectionStatus(name string) string {
	st, _ := c.CollectionStatusErr(name)
	return st
}

// CollectionStatusErr is CollectionStatus plus the first load error: on an
// error the status ("deleted" when nothing else matched) is not reliable.
func (c *Collections) CollectionStatusErr(name string) (string, error) {
	n := NormalizeCollectionName(name)
	if n == "" {
		return "general", nil
	}
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	var first error
	f, err := c.loadFileLocked()
	if err != nil {
		first = err
	} else if indexOfFold(f.Collections, n) >= 0 {
		return "active", nil
	}
	af, err := c.loadArchiveLocked()
	if err != nil {
		if first == nil {
			first = err
		}
	} else if archivedIndex(af.Collections, n) >= 0 {
		return "archived", nil
	}
	return "deleted", first
}

// subDirs lists the directory names under dir (missing ⇒ none).
func subDirs(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// RepairArchive reconciles collections.json, archive.json and the directories
// after an interrupted archive/restore. It never deletes anything; it returns
// how many collections it fixed.
func (c *Collections) RepairArchive() (int, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return 0, err
	}
	af, err := c.loadArchiveLocked()
	if err != nil {
		return 0, err
	}
	active, arch := collectionctx.In(c.root), c.archiveStore()
	fixed := 0
	fChanged, aChanged := false, false

	for i := range af.Collections {
		e := &af.Collections[i]
		touched := false
		if k := indexOfFold(f.Collections, e.Name); k >= 0 {
			canon := f.Collections[k]
			p := f.Profiles[canon]
			if e.Color == "" {
				e.Color = f.Colors[canon]
			}
			if e.Icon == "" {
				e.Icon = f.Icons[canon]
			}
			if e.Squad == "" {
				e.Squad = p.Squad
			}
			if e.Cwd == "" {
				e.Cwd = p.Cwd
			}
			if len(e.MCPEnvironments) == 0 {
				e.MCPEnvironments = copyBindings(p.MCPEnvironments)
			}
			if len(e.MCPServers) == 0 {
				e.MCPServers = copyServers(p.MCPServers)
			}
			if e.ArchivedAt.IsZero() {
				e.ArchivedAt = time.Now().UTC()
			}
			aChanged = true
			if err := c.saveArchiveLocked(af); err != nil {
				return fixed, err
			}
			removeActive(&f, canon)
			fChanged = true
			touched = true
		}
		src := active.Dir(e.Name)
		if _, err := os.Stat(src); err == nil {
			if err := moveDir(src, arch.Dir(e.Name)); err != nil {
				log.Printf("sessions: repair archive: %v", err)
			} else {
				touched = true
			}
		}
		if touched {
			fixed++
		}
	}
	if fChanged {
		if err := c.saveFileLocked(f); err != nil {
			return fixed, err
		}
	}

	known := func(name string) bool {
		return indexOfFold(f.Collections, name) >= 0 || archivedIndex(af.Collections, name) >= 0
	}
	for _, root := range []*collectionctx.Store{arch, active} {
		base := filepath.Dir(root.Dir("x"))
		for _, d := range subDirs(base) {
			if known(d) {
				continue
			}
			if root != arch {
				if err := moveDir(root.Dir(d), arch.Dir(d)); err != nil {
					log.Printf("sessions: repair archive: %v", err)
					continue
				}
			}
			log.Printf("sessions: repair archive: directory %q named in no collection file, archived", d)
			af.Collections = append(af.Collections, ArchivedCollection{Name: d, ArchivedAt: time.Now().UTC()})
			aChanged = true
			fixed++
		}
	}
	if aChanged {
		if err := c.saveArchiveLocked(af); err != nil {
			return fixed, err
		}
	}
	return fixed, nil
}

// ArchivedMCPEnvironments returns a copy of an archived collection's
// connector → environment bindings, as archive.json keeps them. An error means
// archive.json could not be read or does not hold name.
func (c *Collections) ArchivedMCPEnvironments(name string) (map[string]string, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	af, err := c.loadArchiveLocked()
	if err != nil {
		return nil, err
	}
	i := archivedIndex(af.Collections, strings.TrimSpace(name))
	if i < 0 {
		return nil, os.ErrNotExist
	}
	return copyBindings(af.Collections[i].MCPEnvironments), nil
}

// ArchivedMCPServers returns a copy of an archived collection's MCP server
// list, as archive.json keeps it. An error means archive.json could not be read
// or does not hold name.
func (c *Collections) ArchivedMCPServers(name string) ([]string, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	af, err := c.loadArchiveLocked()
	if err != nil {
		return nil, err
	}
	i := archivedIndex(af.Collections, strings.TrimSpace(name))
	if i < 0 {
		return nil, os.ErrNotExist
	}
	return copyServers(af.Collections[i].MCPServers), nil
}
