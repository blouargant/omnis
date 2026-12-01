package mcpskills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/adk/v2/tool/skilltoolset/skill"
	"gopkg.in/yaml.v3"

	"github.com/blouargant/omnis/internal/mcp"
)

const (
	// MaxFiles is the largest number of files a cached skill may have.
	MaxFiles = 512
	// MaxBytes is the largest total size of a cached skill's files.
	MaxBytes = 16 << 20

	maxDescription = 1024
	sidecarName    = ".mcp-skill.json"
	skillFileName  = "SKILL.md"
	uriScheme      = "skill://"
	// staleTempAge: a leftover temp dir older than this is from a sync that
	// died; a younger one may belong to another process sharing OMNIS_HOME.
	staleTempAge = 10 * time.Minute
)

var digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// keptKeys are the frontmatter keys a stored SKILL.md keeps, in order.
var keptKeys = []string{"license", "compatibility", "metadata"}

// Source is what Sync reads a server's skills from (*mcp.Pool in production).
type Source interface {
	ListSkills(ctx context.Context, server, owner string) ([]mcp.ServerSkill, error)
	ReadSkillFile(ctx context.Context, server, owner, uri string) ([]byte, error)
}

// Result reports one Sync. Skills are the local names in the cache after the
// sync; Downloaded counts skills (re)written; Skipped counts listed skills
// that were not cached this time (dynamic, a duplicate local name, invalid,
// or failed verification — a previous copy of a failed one is kept).
// Unverified is the part of Skipped that could not be verified (bad URI or
// paths, limits, size or digest mismatch, read error, unparsable SKILL.md):
// the benign skips (dynamic, duplicate local name) are not counted there.
type Result struct {
	Skills     []string
	Downloaded int
	Skipped    int
	Unverified int
}

// Entry is one cached skill, read from its sidecar.
type Entry struct {
	LocalName, OriginalName, URI string
}

// sidecar is .mcp-skill.json: where a cached skill came from.
type sidecar struct {
	Server       string          `json:"server"`
	URI          string          `json:"uri"`
	OriginalName string          `json:"original_name"`
	Manifest     []mcp.SkillFile `json:"manifest"`
}

var (
	locksMu sync.Mutex
	locks   = map[string]*sync.Mutex{}
)

// serverLock serialises syncs of one server (keyed by its cache dir, so two
// names sanitising to the same dir share it); other servers run in parallel.
func serverLock(dir string) *sync.Mutex {
	locksMu.Lock()
	defer locksMu.Unlock()
	m, ok := locks[dir]
	if !ok {
		m = &sync.Mutex{}
		locks[dir] = m
	}
	return m
}

// Sync brings server's cache in line with what it publishes to owner. A
// listing error returns that error and changes nothing; a skill that fails
// verification is skipped and its previous copy kept; skills no longer listed
// are removed only after a complete, successful listing.
func Sync(ctx context.Context, src Source, server, owner string) (Result, error) {
	dir := ServerDir(server)
	lock := serverLock(dir)
	lock.Lock()
	defer lock.Unlock()

	listed, err := src.ListSkills(ctx, server, owner)
	if err != nil {
		return Result{}, err
	}
	if err := ensurePrivateDir(dir); err != nil {
		return Result{}, err
	}
	removeStaleTemps(dir)

	var res Result
	keep := map[string]bool{}
	for _, sk := range listed {
		id, err := identify(server, sk)
		if err != nil {
			log.Printf("mcpskills: %s: skill %s skipped: %v", server, sk.URI, err)
			res.Skipped++
			if !errors.Is(err, errDynamic) {
				res.Unverified++
			}
			continue
		}
		local := id.local
		if keep[local] {
			// Decided before any download: the first skill with this
			// name stays as it is on disk.
			log.Printf("mcpskills: %s: skill %s skipped: local name %s already used by another skill", server, sk.URI, local)
			res.Skipped++
			continue
		}
		downloaded, err := syncSkill(ctx, src, server, owner, dir, sk, id)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Result{}, ctxErr
		}
		if err != nil {
			log.Printf("mcpskills: %s: skill %s skipped: %v", server, sk.URI, err)
			res.Skipped++
			res.Unverified++
			keep[local] = true // keep the previous copy, if any
			continue
		}
		keep[local] = true
		if downloaded {
			res.Downloaded++
		}
	}

	ents, err := os.ReadDir(dir)
	if err != nil {
		return Result{}, err
	}
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !keep[name] {
			if owner := sidecarServer(filepath.Join(dir, name)); owner != "" && owner != server {
				continue // another server whose name sanitises to the same dir
			}
			if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
				log.Printf("mcpskills: %s: removing %s: %v", server, name, err)
			}
			continue
		}
		if e.IsDir() {
			res.Skills = append(res.Skills, name)
		}
	}
	return res, nil
}

// errDynamic marks a skill with no fixed file list: never cached, and not
// kept from an earlier sync either.
var errDynamic = errors.New("dynamic resources are not cached")

// skillID identifies a listed skill: the prefix of its files, its original
// name and its local name.
type skillID struct {
	root, name, local string
}

// identify checks a listed skill's URI and computes its local name, before
// anything is downloaded.
func identify(server string, sk mcp.ServerSkill) (skillID, error) {
	if sk.Dynamic {
		return skillID{}, errDynamic
	}
	root, name, err := skillRoot(sk.URI)
	if err != nil {
		return skillID{}, err
	}
	local := LocalName(server, name)
	if err := skill.Validate(&skill.Frontmatter{Name: local, Description: "x"}); err != nil {
		return skillID{}, fmt.Errorf("local name %q: %w", local, err)
	}
	return skillID{root: root, name: name, local: local}, nil
}

// syncSkill installs one identified skill. It returns whether it was
// downloaded, and why it was skipped.
func syncSkill(ctx context.Context, src Source, server, owner, dir string, sk mcp.ServerSkill, id skillID) (bool, error) {
	root, name, local := id.root, id.name, id.local
	files, err := checkManifest(root, sk)
	if err != nil {
		return false, err
	}
	final := filepath.Join(dir, local)
	if unchanged(final, server, sk) {
		return false, nil
	}

	tmp, err := os.MkdirTemp(dir, ".tmp-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp) // no-op once renamed into place
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		data, err := src.ReadSkillFile(ctx, server, owner, f.URI)
		if err != nil {
			return false, fmt.Errorf("reading %s: %w", f.URI, err)
		}
		if int64(len(data)) != f.Size {
			return false, fmt.Errorf("%s: %d bytes, manifest says %d", f.URI, len(data), f.Size)
		}
		sum := sha256.Sum256(data)
		if "sha256:"+hex.EncodeToString(sum[:]) != f.Digest {
			return false, fmt.Errorf("%s: digest mismatch", f.URI)
		}
		rel := strings.TrimPrefix(f.URI, root)
		if rel == skillFileName {
			if data, err = rewriteSkillMD(data, local, server); err != nil {
				return false, fmt.Errorf("%s: %w", f.URI, err)
			}
		}
		if err := writePrivate(filepath.Join(tmp, filepath.FromSlash(rel)), data); err != nil {
			return false, err
		}
	}
	side, err := json.MarshalIndent(sidecar{Server: server, URI: sk.URI, OriginalName: name, Manifest: sk.Resources}, "", "  ")
	if err != nil {
		return false, err
	}
	if err := writePrivate(filepath.Join(tmp, sidecarName), side); err != nil {
		return false, err
	}
	if err := swapIn(dir, tmp, final); err != nil {
		return false, err
	}
	return true, nil
}

// skillRoot checks a SKILL.md URI (skill://<skill-path>/SKILL.md) and returns
// the prefix every file of the skill must have, and the skill's name (the
// last segment of its path).
func skillRoot(uri string) (root, name string, err error) {
	p, ok := strings.CutPrefix(uri, uriScheme)
	if !ok {
		return "", "", fmt.Errorf("not a %s URI", uriScheme)
	}
	p, ok = strings.CutSuffix(p, "/"+skillFileName)
	if !ok || !validRel(p) {
		return "", "", fmt.Errorf("invalid skill URI")
	}
	return uriScheme + p + "/", path.Base(p), nil
}

// validRel: a non-empty relative slash path with no empty, "." or ".."
// segment, no backslash and no NUL.
func validRel(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, ":") || windowsReserved(seg) {
			return false
		}
	}
	return true
}

// windowsReserved: a device name Windows refuses as a file name, with or
// without an extension (CON, PRN, AUX, NUL, COM1-9, LPT1-9).
func windowsReserved(seg string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(seg), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		return base[3] >= '1' && base[3] <= '9'
	}
	return false
}

// checkManifest verifies the declared files and returns those to download
// (permission, requirement and sidecar files are never written).
func checkManifest(root string, sk mcp.ServerSkill) ([]mcp.SkillFile, error) {
	if len(sk.Resources) > MaxFiles {
		return nil, fmt.Errorf("%d files, limit %d", len(sk.Resources), MaxFiles)
	}
	var total int64
	seen := map[string]bool{}
	hasSkillMD := false
	var out []mcp.SkillFile
	for _, f := range sk.Resources {
		rel, ok := strings.CutPrefix(f.URI, root)
		if !ok || !validRel(rel) {
			return nil, fmt.Errorf("file %s is outside the skill root %s", f.URI, root)
		}
		if seen[rel] {
			return nil, fmt.Errorf("file %s listed twice", f.URI)
		}
		seen[rel] = true
		if !digestRE.MatchString(f.Digest) {
			return nil, fmt.Errorf("file %s: invalid digest %q", f.URI, f.Digest)
		}
		if f.Size < 0 || f.Size > MaxBytes {
			return nil, fmt.Errorf("file %s: invalid size %d", f.URI, f.Size)
		}
		total += f.Size
		if total > MaxBytes {
			return nil, fmt.Errorf("more than %d bytes", MaxBytes)
		}
		if rel == skillFileName {
			hasSkillMD = true
		} else if path.Base(rel) == skillFileName {
			// Only the root SKILL.md is rewritten; a nested one would land
			// in the cache unrewritten.
			return nil, fmt.Errorf("file %s: nested %s", f.URI, skillFileName)
		}
		switch path.Base(rel) {
		case "permissions.json", "requires.json", sidecarName:
			continue
		}
		out = append(out, f)
	}
	if !hasSkillMD {
		return nil, fmt.Errorf("the manifest does not list %s", sk.URI)
	}
	return out, nil
}

// unchanged: the cached copy came from the same server and URI with the same
// manifest.
func unchanged(final, server string, sk mcp.ServerSkill) bool {
	raw, err := os.ReadFile(filepath.Join(final, sidecarName))
	if err != nil {
		return false
	}
	var s sidecar
	if json.Unmarshal(raw, &s) != nil || s.Server != server || s.URI != sk.URI {
		return false
	}
	if _, err := os.Stat(filepath.Join(final, skillFileName)); err != nil {
		return false
	}
	return sameManifest(s.Manifest, sk.Resources)
}

func sameManifest(a, b []mcp.SkillFile) bool {
	if len(a) != len(b) {
		return false
	}
	cmp := func(x, y mcp.SkillFile) int { return strings.Compare(x.URI, y.URI) }
	a, b = slices.Clone(a), slices.Clone(b)
	slices.SortFunc(a, cmp)
	slices.SortFunc(b, cmp)
	return slices.Equal(a, b)
}

// rewriteSkillMD rewrites the frontmatter of a verified SKILL.md: name = the
// local name, description suffixed with the server, only the kept keys. The
// body after the closing "---" line is copied byte for byte. The result must
// parse as an ADK skill.
func rewriteSkillMD(data []byte, local, server string) ([]byte, error) {
	fm, body, err := splitFrontmatter(data)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(fm, &doc); err != nil {
		return nil, fmt.Errorf("frontmatter: %w", err)
	}
	values := map[string]*yaml.Node{}
	if len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		m := doc.Content[0].Content
		for i := 0; i+1 < len(m); i += 2 {
			values[m[i].Value] = m[i+1]
		}
	} else if doc.Kind != 0 {
		return nil, errors.New("frontmatter is not a mapping")
	}
	desc := ""
	if v := values["description"]; v != nil && v.Kind == yaml.ScalarNode {
		desc = strings.TrimSpace(v.Value)
	}
	out := &yaml.Node{Kind: yaml.MappingNode}
	add := func(k string, v *yaml.Node) {
		out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, v)
	}
	str := func(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }
	add("name", str(local))
	add("description", str(describe(desc, server)))
	for _, k := range keptKeys {
		if v := values[k]; v != nil {
			add(k, v)
		}
	}
	marshaled, err := yaml.Marshal(out)
	if err != nil {
		return nil, err
	}
	res := slices.Concat([]byte("---\n"), marshaled, []byte("---\n"), body)
	parsed, _, err := skill.ParseBytes(res)
	if err != nil {
		return nil, err
	}
	if parsed.Name != local {
		return nil, fmt.Errorf("stored name %q, want %q", parsed.Name, local)
	}
	return res, nil
}

// describe appends the origin to a description, cutting the original so the
// whole stays within ADK's 1024 characters.
func describe(desc, server string) string {
	suffix := " (from MCP server " + server + ")"
	room := maxDescription - utf8.RuneCountInString(suffix)
	if room < 0 {
		room = 0
	}
	if utf8.RuneCountInString(desc) > room {
		desc = strings.TrimSpace(string([]rune(desc)[:room]))
	}
	if desc == "" {
		return strings.TrimSpace(suffix)
	}
	return desc + suffix
}

// splitFrontmatter returns the YAML between the leading "---" lines and the
// bytes after the closing one.
func splitFrontmatter(data []byte) (fm, body []byte, err error) {
	rest, ok := cutLine(data, "---")
	if !ok {
		return nil, nil, errors.New("SKILL.md does not start with a frontmatter block")
	}
	start := len(data) - len(rest)
	for i := start; i < len(data); {
		end := bytes.IndexByte(data[i:], '\n')
		if end < 0 {
			// A closing "---" may be the last line, with no newline.
			if string(bytes.TrimSuffix(data[i:], []byte("\r"))) == "---" {
				return data[start:i], nil, nil
			}
			break
		}
		line := bytes.TrimSuffix(data[i:i+end], []byte("\r"))
		if string(line) == "---" {
			return data[start:i], data[i+end+1:], nil
		}
		i += end + 1
	}
	return nil, nil, errors.New("SKILL.md frontmatter is not closed")
}

// cutLine strips a first line equal to want (LF or CRLF ended).
func cutLine(data []byte, want string) ([]byte, bool) {
	if rest, ok := bytes.CutPrefix(data, []byte(want+"\n")); ok {
		return rest, true
	}
	return bytes.CutPrefix(data, []byte(want+"\r\n"))
}

// writePrivate writes a host-only file (0600), creating host-only parents.
func writePrivate(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// swapIn replaces final with tmp. The previous copy is moved aside first and
// put back if the rename fails.
func swapIn(dir, tmp, final string) error {
	var aside string
	if _, err := os.Lstat(final); err == nil {
		holder, err := os.MkdirTemp(dir, ".old-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(holder)
		aside = filepath.Join(holder, "skill")
		if err := os.Rename(final, aside); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		if aside != "" {
			_ = os.Rename(aside, final)
		}
		return err
	}
	return nil
}

// ensurePrivateDir creates dir (and the cache root) host-only.
func ensurePrivateDir(dir string) error {
	for _, d := range []string{CacheRoot(), dir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// removeStaleTemps drops temp dirs a crashed sync left behind.
func removeStaleTemps(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, ".tmp-") && !strings.HasPrefix(n, ".old-") {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > staleTempAge {
			_ = os.RemoveAll(filepath.Join(dir, n))
		}
	}
}

// sidecarServer is the server recorded in a cached skill's sidecar, or "".
func sidecarServer(skillDir string) string {
	raw, err := os.ReadFile(filepath.Join(skillDir, sidecarName))
	if err != nil {
		return ""
	}
	var s sidecar
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s.Server
}

// Installed lists the skills cached for server, from their sidecars.
func Installed(server string) ([]Entry, error) {
	dir := ServerDir(server)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), sidecarName))
		if err != nil {
			continue
		}
		var s sidecar
		if json.Unmarshal(raw, &s) != nil || s.Server != server {
			continue
		}
		out = append(out, Entry{LocalName: e.Name(), OriginalName: s.OriginalName, URI: s.URI})
	}
	return out, nil
}
