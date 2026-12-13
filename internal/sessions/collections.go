package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/blouargant/omnis/internal/collectionctx"
	"github.com/blouargant/omnis/internal/paths"
)

// GeneralCollection is the name of the virtual default collection. A session
// with an empty SessionMeta.Collection field belongs here. General is never
// stored in collections.json and cannot be renamed or deleted — it is the
// always-present bucket for sessions not filed under a user-created collection.
const GeneralCollection = "General"

// MaxCollectionNameLen bounds a collection name so it stays a sane label and a
// safe gin path segment.
const MaxCollectionNameLen = 60

// collectionsMu serialises the read-modify-write of collections.json, mirroring
// the per-session convLocks discipline (there is a single shared file here, so a
// single mutex suffices).
var collectionsMu sync.Mutex

// Collections is the collections store rooted at one state root: the shared
// $OMNIS_HOME, or a user's directory in the shared (cookie-identity) server.
// It owns root/collections.json and the per-collection prose under
// root/collections/. The package-level functions operate on the shared root.
type Collections struct{ root string }

// CollectionsIn returns the collections store rooted at root.
func CollectionsIn(root string) *Collections { return &Collections{root: root} }

// sharedCollections is the store at the shared state root, resolved per call so
// tests can redirect it via t.Setenv("OMNIS_HOME", ...).
func sharedCollections() *Collections { return CollectionsIn(paths.ConfigWriteDir()) }

// Package-level wrappers over the shared root (single-user mode, CLI/TUI, agent).

// CollectionsPath returns the on-disk path of the shared collections list.
func CollectionsPath() string { return sharedCollections().CollectionsPath() }

// ListCollections lists the shared root's collections.
func ListCollections() ([]string, error) { return sharedCollections().ListCollections() }

// AddCollection adds a collection to the shared root.
func AddCollection(name string) ([]string, bool, error) {
	return sharedCollections().AddCollection(name)
}

// RemoveCollection removes a collection from the shared root.
func RemoveCollection(name string) ([]string, bool, error) {
	return sharedCollections().RemoveCollection(name)
}

// RenameCollection renames a collection in the shared root.
func RenameCollection(old, newName string) ([]string, bool, error) {
	return sharedCollections().RenameCollection(old, newName)
}

// CollectionColors returns the shared root's colour map.
func CollectionColors() (map[string]string, error) { return sharedCollections().CollectionColors() }

// SetCollectionColor sets a collection colour in the shared root.
func SetCollectionColor(name, color string) error {
	return sharedCollections().SetCollectionColor(name, color)
}

// CollectionIcons returns the shared root's icon map.
func CollectionIcons() (map[string]string, error) { return sharedCollections().CollectionIcons() }

// SetCollectionIcon sets a collection icon in the shared root.
func SetCollectionIcon(name, icon string) error {
	return sharedCollections().SetCollectionIcon(name, icon)
}

// CollectionProfile returns a shared-root collection's (squad, cwd) defaults.
func CollectionProfile(name string) (squad, cwd string) {
	return sharedCollections().CollectionProfile(name)
}

// SetCollectionProfile sets a shared-root collection's squad/cwd.
func SetCollectionProfile(name, squad, cwd string) error {
	return sharedCollections().SetCollectionProfile(name, squad, cwd)
}

// CollectionProfileFull returns a shared-root collection's full scalar bag.
func CollectionProfileFull(name string) CollectionProfileData {
	return sharedCollections().CollectionProfileFull(name)
}

// UpdateCollectionProfile atomically mutates a shared-root collection's profile.
func UpdateCollectionProfile(name string, mutate func(p *CollectionProfileData)) error {
	return sharedCollections().UpdateCollectionProfile(name, mutate)
}

// collectionsFile is the on-disk shape of collections.json: an ordered list of
// user-created collection names, plus an optional per-collection colour map
// (keyed by the canonical stored name). General is virtual and never appears
// here. The colour is a short palette token (e.g. "blue") chosen by the web UI;
// the actual rendered colour is resolved theme-side from that token, so no hex
// value is stored.
type collectionsFile struct {
	Collections []string          `json:"collections"`
	Colors      map[string]string `json:"colors,omitempty"`
	// Icons maps a collection (canonical stored name) to a Lucide icon name. The
	// server checks names against the catalogue (internal/collicons); here only
	// the shape is checked.
	Icons map[string]string `json:"icons,omitempty"`
	// Profiles carries per-collection scalar defaults seeded onto new chats
	// filed under the collection (keyed by the canonical stored name). The
	// instructions live in per-collection files under internal/collectionctx and
	// the memories under internal/collmem; only these small scalars live in this
	// atomic single-file.
	Profiles map[string]collectionProfile `json:"profiles,omitempty"`
	// GeneralMCPEnvironments is General's connector → environment bindings
	// (General has no profile entry: it is virtual).
	GeneralMCPEnvironments map[string]string `json:"general_mcp_environments,omitempty"`
	// GeneralMCPServers is General's list of MCP servers (lower-cased names).
	GeneralMCPServers []string `json:"general_mcp_servers,omitempty"`
}

// collectionProfile is a collection's per-session defaults. Squad is the
// starting squad a new chat in this collection seeds onto (a hint, not a lock —
// routing still runs and the squad can hand back to the router); Cwd is the
// directory a new chat starts in. Both empty ⇒ the collection carries no
// defaults and new chats behave exactly as before.
//
// Files written by older builds may also carry memory_size / auto_update /
// last_memory_update (the removed Memory text's size and auto-update worker):
// JSON decoding ignores them and the next write drops them.
type collectionProfile struct {
	Squad string `json:"squad,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
	// MCPEnvironments binds an MCP connector (lower-cased name) to the real
	// server it uses in this collection: a server name, or "none" (no tools
	// even when the connector has a default). No key = use the default.
	MCPEnvironments map[string]string `json:"mcp_environments,omitempty"`
	// MCPServers lists MCP servers (lower-cased names) whose tools every agent
	// of this collection's conversations gets.
	MCPServers []string `json:"mcp_servers,omitempty"`
}

func (p collectionProfile) isZero() bool {
	return p.Squad == "" && p.Cwd == "" && len(p.MCPEnvironments) == 0 && len(p.MCPServers) == 0
}

// copyServers returns an independent copy (nil when empty).
func copyServers(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return append([]string(nil), s...)
}

// cleanServers lower-cases and trims names, dropping empties and duplicates
// (first kept).
func cleanServers(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// copyBindings returns an independent copy (nil when empty).
func copyBindings(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// CollectionProfileData is a collection's full per-collection scalar bag.
type CollectionProfileData struct {
	Squad           string
	Cwd             string
	MCPEnvironments map[string]string
	MCPServers      []string
}

// CollectionProfileFull returns the full stored per-collection scalars. A missing
// collection or no recorded profile yields the zero value.
func (c *Collections) CollectionProfileFull(name string) CollectionProfileData {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return CollectionProfileData{}
	}
	i := indexOfFold(f.Collections, name)
	if i < 0 {
		return CollectionProfileData{}
	}
	p := f.Profiles[f.Collections[i]]
	return CollectionProfileData{Squad: p.Squad, Cwd: p.Cwd, MCPEnvironments: copyBindings(p.MCPEnvironments), MCPServers: copyServers(p.MCPServers)}
}

// UpdateCollectionProfile applies mutate to a collection's scalar profile under a
// SINGLE held lock (atomic read-modify-write) and persists the result. All-zero
// after mutation drops the entry. An unknown collection is an error. This is the
// race-safe way to change one field without clobbering a concurrent writer's
// change to another.
func (c *Collections) UpdateCollectionProfile(name string, mutate func(p *CollectionProfileData)) error {
	name = strings.TrimSpace(name)
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return err
	}
	i := indexOfFold(f.Collections, name)
	if i < 0 {
		return fmt.Errorf("collection %q not found", name)
	}
	canon := f.Collections[i]
	cur := f.Profiles[canon]
	d := CollectionProfileData{Squad: cur.Squad, Cwd: cur.Cwd, MCPEnvironments: copyBindings(cur.MCPEnvironments), MCPServers: copyServers(cur.MCPServers)}
	mutate(&d)
	p := collectionProfile{
		Squad:           strings.TrimSpace(d.Squad),
		Cwd:             strings.TrimSpace(d.Cwd),
		MCPEnvironments: copyBindings(d.MCPEnvironments),
		MCPServers:      copyServers(d.MCPServers),
	}
	if p.isZero() {
		if f.Profiles != nil {
			delete(f.Profiles, canon)
		}
	} else {
		if f.Profiles == nil {
			f.Profiles = map[string]collectionProfile{}
		}
		f.Profiles[canon] = p
	}
	return c.saveFileLocked(f)
}

// CollectionProfile returns the stored (squad, cwd) defaults. Kept for callers
// that only need the seed scalars.
func (c *Collections) CollectionProfile(name string) (squad, cwd string) {
	p := c.CollectionProfileFull(name)
	return p.Squad, p.Cwd
}

// SetCollectionProfile sets a collection's squad and cwd (both empty ⇒ the
// profile entry is dropped).
func (c *Collections) SetCollectionProfile(name, squad, cwd string) error {
	return c.UpdateCollectionProfile(name, func(p *CollectionProfileData) {
		p.Squad = squad
		p.Cwd = cwd
	})
}

// MaxCollectionColorLen bounds a colour token so it stays a small palette key.
const MaxCollectionColorLen = 24

// CollectionsPath returns the on-disk path for this store's collections list.
func (c *Collections) CollectionsPath() string {
	return filepath.Join(c.root, "collections.json")
}

// NormalizeCollectionName trims a collection name and folds the General bucket
// (blank or "General" in any case) to the empty string, which is how a General
// session is stored. Any other name is returned trimmed and unchanged.
func NormalizeCollectionName(name string) string {
	n := strings.TrimSpace(name)
	if n == "" || strings.EqualFold(n, GeneralCollection) {
		return ""
	}
	return n
}

// ValidCollectionName reports whether name is an acceptable user-created
// collection label: non-blank, not "General" (reserved for the virtual bucket),
// within the length cap, no path separators or control characters (so it is safe
// as a gin path segment and a display label).
func ValidCollectionName(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" || len(n) > MaxCollectionNameLen {
		return false
	}
	if strings.EqualFold(n, GeneralCollection) {
		return false
	}
	for _, r := range n {
		if r < 0x20 || r == '/' || r == '\\' || r == 0x7f {
			return false
		}
	}
	return true
}

// loadFileLocked reads collections.json into its full shape (names + colours). A
// missing/empty file yields a zero-value struct. Must be called with
// collectionsMu held.
func (c *Collections) loadFileLocked() (collectionsFile, error) {
	data, err := os.ReadFile(c.CollectionsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return collectionsFile{}, nil
		}
		return collectionsFile{}, err
	}
	if len(data) == 0 {
		return collectionsFile{}, nil
	}
	var f collectionsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return collectionsFile{}, err
	}
	return f, nil
}

// loadCollectionsLocked reads just the ordered name list. Must be called with
// collectionsMu held.
func (c *Collections) loadCollectionsLocked() ([]string, error) {
	f, err := c.loadFileLocked()
	if err != nil {
		return nil, err
	}
	return f.Collections, nil
}

// pruneColorsLocked drops colour entries whose collection no longer exists so a
// deleted/renamed collection never leaves an orphaned colour behind.
func pruneColorsLocked(f *collectionsFile) {
	if len(f.Colors) == 0 {
		return
	}
	for key := range f.Colors {
		if indexOfFold(f.Collections, key) < 0 {
			delete(f.Colors, key)
		}
	}
	if len(f.Colors) == 0 {
		f.Colors = nil
	}
}

// pruneIconsLocked drops icon entries whose collection no longer exists.
func pruneIconsLocked(f *collectionsFile) {
	for key := range f.Icons {
		if indexOfFold(f.Collections, key) < 0 {
			delete(f.Icons, key)
		}
	}
	if len(f.Icons) == 0 {
		f.Icons = nil
	}
}

// pruneProfilesLocked drops profile entries whose collection no longer exists,
// mirroring pruneColorsLocked so a deleted/renamed collection leaves no orphaned
// profile behind, and empty entries (e.g. a legacy profile that held only the
// removed memory scalars).
func pruneProfilesLocked(f *collectionsFile) {
	if len(f.Profiles) == 0 {
		return
	}
	for key := range f.Profiles {
		if indexOfFold(f.Collections, key) < 0 || f.Profiles[key].isZero() {
			delete(f.Profiles, key)
		}
	}
	if len(f.Profiles) == 0 {
		f.Profiles = nil
	}
}

// saveFileLocked writes the full collections file (names + colours) atomically
// (temp file + rename, like SaveConversationFile). Must be called with
// collectionsMu held.
func (c *Collections) saveFileLocked(f collectionsFile) error {
	pruneColorsLocked(&f)
	pruneIconsLocked(&f)
	pruneProfilesLocked(&f)
	if len(f.GeneralMCPEnvironments) == 0 {
		f.GeneralMCPEnvironments = nil
	}
	if len(f.GeneralMCPServers) == 0 {
		f.GeneralMCPServers = nil
	}
	dir := c.root
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "collections_*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, c.CollectionsPath()); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// ListCollections returns the ordered user-created collection names (excluding
// the virtual General). A missing file yields an empty slice.
func (c *Collections) ListCollections() ([]string, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	return c.loadCollectionsLocked()
}

// indexOfFold returns the index of name in names using case-insensitive
// comparison, or -1 when absent.
func indexOfFold(names []string, name string) int {
	for i, n := range names {
		if strings.EqualFold(n, name) {
			return i
		}
	}
	return -1
}

// AddCollection appends a new collection to the list if it is valid and not
// already present (case-insensitive). Returns the updated ordered list and
// whether a new entry was added. An invalid name is an error.
func (c *Collections) AddCollection(name string) ([]string, bool, error) {
	name = strings.TrimSpace(name)
	if !ValidCollectionName(name) {
		return nil, false, fmt.Errorf("invalid collection name %q", name)
	}
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil, false, err
	}
	if indexOfFold(f.Collections, name) >= 0 {
		return f.Collections, false, nil // already present — idempotent
	}
	if archived, err := c.isArchivedLocked(name); err != nil {
		return nil, false, err
	} else if archived {
		return nil, false, ErrArchivedName
	}
	f.Collections = append(f.Collections, name)
	if err := c.saveFileLocked(f); err != nil {
		return nil, false, err
	}
	return f.Collections, true, nil
}

// RemoveCollection drops name from the list (case-insensitive), along with any
// colour recorded for it. Returns the updated list and whether an entry was
// removed. Cascading member sessions back to General is the caller's
// responsibility (it owns the session registry).
func (c *Collections) RemoveCollection(name string) ([]string, bool, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil, false, err
	}
	i := indexOfFold(f.Collections, name)
	if i < 0 {
		return f.Collections, false, nil
	}
	canon := f.Collections[i]
	if f.Colors != nil {
		delete(f.Colors, canon)
	}
	if f.Icons != nil {
		delete(f.Icons, canon)
	}
	if f.Profiles != nil {
		delete(f.Profiles, canon)
	}
	f.Collections = append(f.Collections[:i:i], f.Collections[i+1:]...)
	if err := c.saveFileLocked(f); err != nil {
		return nil, false, err
	}
	// Best-effort: drop the collection's prose (instructions/memory) too. A
	// failure here leaves an orphaned dir but never blocks the delete.
	_ = collectionctx.In(c.root).RemoveDir(canon)
	return f.Collections, true, nil
}

// RenameCollection replaces old with newName in the list, preserving its
// position (and migrating any colour to the new name). Returns the updated list
// and whether the rename happened. It errors on an invalid newName or when
// newName collides with a different existing collection. Cascading member
// sessions to the new name is the caller's responsibility.
func (c *Collections) RenameCollection(old, newName string) ([]string, bool, error) {
	newName = strings.TrimSpace(newName)
	if !ValidCollectionName(newName) {
		return nil, false, fmt.Errorf("invalid collection name %q", newName)
	}
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil, false, err
	}
	names := f.Collections
	i := indexOfFold(names, old)
	if i < 0 {
		return names, false, nil
	}
	// A no-op rename to the same name (possibly different case) just updates the
	// stored casing. A collision with a *different* existing entry is rejected.
	if j := indexOfFold(names, newName); j >= 0 && j != i {
		return names, false, fmt.Errorf("collection %q already exists", newName)
	}
	if archived, err := c.isArchivedLocked(newName); err != nil {
		return nil, false, err
	} else if archived {
		return nil, false, ErrArchivedName
	}
	oldCanon := names[i]
	renamed := !strings.EqualFold(oldCanon, newName)
	// The maps are keyed by the exact stored name, so a case-only rename must
	// move their keys too (renamed only drives the prose-dir move).
	moved := oldCanon != newName
	if f.Colors != nil && moved {
		if col, ok := f.Colors[oldCanon]; ok {
			delete(f.Colors, oldCanon)
			f.Colors[newName] = col
		}
	}
	if f.Icons != nil && moved {
		if ic, ok := f.Icons[oldCanon]; ok {
			delete(f.Icons, oldCanon)
			f.Icons[newName] = ic
		}
	}
	if f.Profiles != nil && moved {
		if p, ok := f.Profiles[oldCanon]; ok {
			delete(f.Profiles, oldCanon)
			f.Profiles[newName] = p
		}
	}
	names[i] = newName
	if err := c.saveFileLocked(f); err != nil {
		return nil, false, err
	}
	// Best-effort: migrate the prose dir so instructions/memory follow the new
	// name. A case-only change resolves to the same dir (no-op inside RenameDir).
	if renamed {
		_ = collectionctx.In(c.root).RenameDir(oldCanon, newName)
	}
	return names, true, nil
}

// ValidCollectionColor reports whether color is an acceptable palette token: the
// empty string (meaning "no colour / default"), or a short slug of lowercase
// letters, digits and hyphens. The web UI owns the actual palette; the server
// only persists the token, so this is a defensive shape check, not a whitelist.
func ValidCollectionColor(color string) bool {
	color = strings.TrimSpace(color)
	if color == "" {
		return true
	}
	if len(color) > MaxCollectionColorLen {
		return false
	}
	for _, r := range color {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return false
		}
	}
	return true
}

// CollectionColors returns the name→colour map (canonical stored names). A
// missing file or no recorded colours yields an empty map.
func (c *Collections) CollectionColors() (map[string]string, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(f.Colors))
	for k, v := range f.Colors {
		out[k] = v
	}
	return out, nil
}

// SetCollectionColor sets (or, with an empty color, clears) the colour of an
// existing collection. The colour is keyed by the collection's canonical stored
// name. An unknown collection is an error; an invalid colour token is an error.
func (c *Collections) SetCollectionColor(name, color string) error {
	name = strings.TrimSpace(name)
	color = strings.TrimSpace(color)
	if !ValidCollectionColor(color) {
		return fmt.Errorf("invalid collection colour %q", color)
	}
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return err
	}
	i := indexOfFold(f.Collections, name)
	if i < 0 {
		return fmt.Errorf("collection %q not found", name)
	}
	canon := f.Collections[i]
	if color == "" {
		if f.Colors != nil {
			delete(f.Colors, canon)
		}
	} else {
		if f.Colors == nil {
			f.Colors = map[string]string{}
		}
		f.Colors[canon] = color
	}
	return c.saveFileLocked(f)
}

// ValidCollectionIcon reports whether icon has the shape of an icon name: empty
// (no icon) or a lowercase slug of letters, digits and hyphens, starting with a
// letter or digit, at most 64 characters.
func ValidCollectionIcon(icon string) bool {
	if icon == "" {
		return true
	}
	if len(icon) > 64 || icon[0] == '-' {
		return false
	}
	for _, r := range icon {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return false
		}
	}
	return true
}

// CollectionIcons returns the name→icon map (canonical stored names).
func (c *Collections) CollectionIcons() (map[string]string, error) {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(f.Icons))
	for k, v := range f.Icons {
		out[k] = v
	}
	return out, nil
}

// SetCollectionIcon sets (or, with an empty icon, clears) the icon of an
// existing collection, keyed by its canonical stored name.
func (c *Collections) SetCollectionIcon(name, icon string) error {
	name = strings.TrimSpace(name)
	icon = strings.TrimSpace(icon)
	if !ValidCollectionIcon(icon) {
		return fmt.Errorf("invalid collection icon %q", icon)
	}
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return err
	}
	i := indexOfFold(f.Collections, name)
	if i < 0 {
		return fmt.Errorf("collection %q not found", name)
	}
	canon := f.Collections[i]
	if icon == "" {
		delete(f.Icons, canon)
	} else {
		if f.Icons == nil {
			f.Icons = map[string]string{}
		}
		f.Icons[canon] = icon
	}
	return c.saveFileLocked(f)
}

// MCPEnvironments returns a copy of a collection's connector → environment
// bindings ("" or General → General's). Unknown collection ⇒ nil.
func (c *Collections) MCPEnvironments(collection string) map[string]string {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil
	}
	if NormalizeCollectionName(collection) == "" {
		return copyBindings(f.GeneralMCPEnvironments)
	}
	i := indexOfFold(f.Collections, strings.TrimSpace(collection))
	if i < 0 {
		return nil
	}
	return copyBindings(f.Profiles[f.Collections[i]].MCPEnvironments)
}

// SetMCPEnvironment binds a connector to a server in a collection ("" or
// General → General). server == "" deletes the binding; "none" is stored as is.
func (c *Collections) SetMCPEnvironment(collection, connector, server string) error {
	key := strings.ToLower(strings.TrimSpace(connector))
	if key == "" {
		return errors.New("connector name is empty")
	}
	server = strings.TrimSpace(server)
	apply := func(m map[string]string) map[string]string {
		m = copyBindings(m)
		if server == "" {
			delete(m, key)
			return m
		}
		if m == nil {
			m = map[string]string{}
		}
		m[key] = server
		return m
	}
	if NormalizeCollectionName(collection) == "" {
		collectionsMu.Lock()
		defer collectionsMu.Unlock()
		f, err := c.loadFileLocked()
		if err != nil {
			return err
		}
		f.GeneralMCPEnvironments = apply(f.GeneralMCPEnvironments)
		return c.saveFileLocked(f)
	}
	return c.UpdateCollectionProfile(collection, func(p *CollectionProfileData) {
		p.MCPEnvironments = apply(p.MCPEnvironments)
	})
}

// NoneBindingsTo lists the collections (General as "General") that bind
// connector (case-insensitive) to "none", i.e. no environment.
func (c *Collections) NoneBindingsTo(connector string) []string {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil
	}
	key := strings.ToLower(strings.TrimSpace(connector))
	has := func(m map[string]string) bool { return m[key] == "none" }
	var out []string
	if has(f.GeneralMCPEnvironments) {
		out = append(out, GeneralCollection)
	}
	for _, name := range f.Collections {
		if has(f.Profiles[name].MCPEnvironments) {
			out = append(out, name)
		}
	}
	return out
}

// BindingsTo lists the collections (General as "General") with a binding that
// names server.
func (c *Collections) BindingsTo(server string) []string {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil
	}
	has := func(m map[string]string) bool {
		for _, v := range m {
			if v == server {
				return true
			}
		}
		return false
	}
	var out []string
	if has(f.GeneralMCPEnvironments) {
		out = append(out, GeneralCollection)
	}
	for _, name := range f.Collections {
		if has(f.Profiles[name].MCPEnvironments) {
			out = append(out, name)
		}
	}
	return out
}

// MCPServers returns a copy of a collection's MCP server list ("" or General →
// General's). Unknown collection ⇒ nil.
func (c *Collections) MCPServers(collection string) []string {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil
	}
	if NormalizeCollectionName(collection) == "" {
		return copyServers(f.GeneralMCPServers)
	}
	i := indexOfFold(f.Collections, strings.TrimSpace(collection))
	if i < 0 {
		return nil
	}
	return copyServers(f.Profiles[f.Collections[i]].MCPServers)
}

// SetMCPServers replaces a collection's MCP server list ("" or General →
// General). Names are lower-cased and trimmed; empties and duplicates are
// dropped; an empty list removes the key.
func (c *Collections) SetMCPServers(collection string, servers []string) error {
	servers = cleanServers(servers)
	if NormalizeCollectionName(collection) == "" {
		collectionsMu.Lock()
		defer collectionsMu.Unlock()
		f, err := c.loadFileLocked()
		if err != nil {
			return err
		}
		f.GeneralMCPServers = servers
		return c.saveFileLocked(f)
	}
	return c.UpdateCollectionProfile(collection, func(p *CollectionProfileData) {
		p.MCPServers = servers
	})
}

// ServersListedBy returns the canonical names of the active collections whose
// list names server (case-insensitive), with General first when its list does.
func (c *Collections) ServersListedBy(server string) []string {
	collectionsMu.Lock()
	defer collectionsMu.Unlock()
	f, err := c.loadFileLocked()
	if err != nil {
		return nil
	}
	key := strings.ToLower(strings.TrimSpace(server))
	has := func(l []string) bool {
		for _, v := range l {
			if v == key {
				return true
			}
		}
		return false
	}
	var out []string
	if has(f.GeneralMCPServers) {
		out = append(out, GeneralCollection)
	}
	for _, name := range f.Collections {
		if has(f.Profiles[name].MCPServers) {
			out = append(out, name)
		}
	}
	return out
}
