package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/configedit"
	depcheck "github.com/blouargant/omnis/internal/deps"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/registrymeta"
	skillpkg "github.com/blouargant/omnis/internal/skills"
)

const (
	maxUploadCompressed   = 5 << 20  // 5 MiB
	maxUploadUncompressed = 50 << 20 // 50 MiB
	maxUploadPerFile      = 10 << 20 // 10 MiB
	maxUploadEntries      = 2000
)

var skillNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// skillsDeps holds resolved filesystem paths for skills management.
type skillsDeps struct {
	RegistryDir              string          // abs path to first-existing registry/skills/ (legacy single-dir callers)
	RegistryAllDirs          []string        // fixed list of skill dirs (tests); production leaves it nil and uses allDirsFn
	allDirsFn                func() []string // recomputes the dirs per call (plugin dirs change at runtime)
	RegistryWriteDir         string          // abs path to registry/skills/ write target (always $OMNIS_HOME)
	AgentYAML                string          // abs path to agent.json (re-read on each request for freshness)
	AgentsRegistryReadDir    string          // abs path to registry/agents/ (read — first-existing-wins)
	AgentsRegistryWriteDir   string          // abs path to registry/agents/ write target (always $OMNIS_HOME)
	RemoteRegistriesCfgWrite string          // abs write target for remote_registries.json
}

// dirs returns the skill directories to read, in precedence order. In
// production it is recomputed on each call: Claude Code plugin skill dirs are
// published (paths.SetPluginSkillDirs) during runtime resolution, after the
// server built its deps, and change when a plugin is enabled or disabled.
func (d skillsDeps) dirs() []string {
	if d.allDirsFn != nil {
		return d.allDirsFn()
	}
	return d.RegistryAllDirs
}

// findSkillDir returns the absolute path of the directory that contains the
// named skill (i.e. <dir>/<name>/SKILL.md exists), searching RegistryAllDirs
// in precedence order. Returns "" when the skill is not found.
func (d skillsDeps) findSkillDir(name string) string {
	for _, dir := range d.dirs() {
		if _, err := os.Stat(filepath.Join(dir, name, "SKILL.md")); err == nil {
			return filepath.Join(dir, name)
		}
	}
	return ""
}

// skillLayerOf returns the layer of the skills dir that holds name, and whether
// a lower-precedence dir also holds a skill of that name.
func (d skillsDeps) skillLayerOf(name string) (layer string, shadows bool) {
	found := false
	for _, dir := range d.dirs() {
		if _, err := os.Stat(filepath.Join(dir, name, "SKILL.md")); err != nil {
			continue
		}
		if !found {
			found = true
			layer = paths.SkillDirLayer(dir)
			continue
		}
		return layer, true
	}
	return layer, false
}

// heldElsewhere reports whether a dir other than the user write dir holds name.
func (d skillsDeps) heldElsewhere(name string) bool {
	for _, dir := range d.dirs() {
		if filepath.Clean(dir) == filepath.Clean(d.RegistryWriteDir) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, name, "SKILL.md")); err == nil {
			return true
		}
	}
	return false
}

type skillRequirement struct {
	Command string `json:"command"`
	Label   string `json:"label,omitempty"`
	Install string `json:"install,omitempty"`
	Present bool   `json:"present"`
}

// skillListItem is a registry skill plus its layer and declared requirements.
type skillListItem struct {
	skillInfo
	Layer     string             `json:"layer"`
	Shadows   bool               `json:"shadows,omitempty"`
	Deletable bool               `json:"deletable"`
	Requires  []skillRequirement `json:"requires,omitempty"`
}

// skillRequires reads the skill's requires.json sidecar (nil when absent).
func skillRequires(name string) []skillRequirement {
	reqs, err := skillpkg.RequiresFor(name)
	if err != nil || len(reqs) == 0 {
		return nil
	}
	out := make([]skillRequirement, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, skillRequirement{
			Command: r.Command,
			Label:   r.Label,
			Install: r.Install.Command(),
			Present: depcheck.Present(r.Command),
		})
	}
	return out
}

// effectiveDir is the dir holding the winning copy of name ("" when absent).
func (d skillsDeps) effectiveDir(name string) string { return d.findSkillDir(name) }

// deletable reports whether the winning copy is the user write dir's own.
func (d skillsDeps) deletable(name string) bool {
	eff := d.effectiveDir(name)
	return eff != "" && filepath.Clean(eff) == filepath.Clean(filepath.Join(d.RegistryWriteDir, name))
}

// isAboveWriteDir reports whether dir (the parent of a skill dir) is searched
// before the user write dir.
func (d skillsDeps) isAboveWriteDir(skillDir string) bool {
	parent := filepath.Clean(filepath.Dir(skillDir))
	wd := filepath.Clean(d.RegistryWriteDir)
	for _, dir := range d.dirs() {
		c := filepath.Clean(dir)
		if c == wd {
			return false
		}
		if c == parent {
			return true
		}
	}
	return false
}

// copySkillDir copies src recursively into dst, keeping regular files and
// their modes. A symlink (to a file or a directory) is followed only when it
// resolves inside src; others are skipped.
func copySkillDir(src, dst string) error {
	root, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	return copyTree(root, root, dst, map[string]bool{})
}

// copyTree copies dir (a resolved real path) into dst. stack holds the real
// dirs on the current recursion path, so a link back to an ancestor is skipped.
func copyTree(root, dir, dst string, stack map[string]bool) error {
	stack[dir] = true
	defer delete(stack, dir)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		target := filepath.Join(dst, e.Name())
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			real, err := filepath.EvalSymlinks(p)
			if err != nil || (real != root && !strings.HasPrefix(real, root+string(filepath.Separator))) {
				continue
			}
			if info, err = os.Stat(real); err != nil {
				continue
			}
			p = real
		}
		switch {
		case info.IsDir():
			if stack[p] {
				continue
			}
			if err := copyTree(root, p, target, stack); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			if err := copyFileMode(p, target, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFileMode(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}

// resolveSkillsDeps derives skills paths from the already-resolved config files.
// Read paths use first-existing-wins so a developer checkout stays visible.
// Write paths always land under $OMNIS_HOME — web UI saves never touch the
// local checkout, mirroring the config write contract.
func resolveSkillsDeps(cfgFiles configFiles) skillsDeps {
	registryWriteDir := paths.SkillsRegistryWriteDir()
	if v := os.Getenv("OMNIS_SKILLS_REGISTRY_DIR"); v != "" {
		registryWriteDir = v
	}
	absWriteReg, _ := filepath.Abs(registryWriteDir)

	// The full ordered list of skill read directories, recomputed per call
	// (plugin skill dirs are published after this runs).
	allDirsFn := skillReadDirs
	absAllDirs := allDirsFn()

	// Legacy single-dir field: first directory that exists (for callers that
	// haven't been updated to multi-dir yet).
	var absReadReg string
	for _, d := range absAllDirs {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			absReadReg = d
			break
		}
	}
	if absReadReg == "" {
		absReadReg = absWriteReg
	}

	absAgentsRead, _ := filepath.Abs(paths.AgentsRegistryDir())
	absAgentsWrite, _ := filepath.Abs(paths.AgentsRegistryWriteDir())
	if v := os.Getenv("OMNIS_AGENTS_REGISTRY_DIR"); v != "" {
		absAgentsRead, _ = filepath.Abs(v)
		absAgentsWrite = absAgentsRead
	}
	absRemoteWrite, _ := filepath.Abs(filepath.Join(paths.ConfigWriteDir(), "remote_registries.json"))
	return skillsDeps{
		RegistryDir:              absReadReg,
		allDirsFn:                allDirsFn,
		RegistryWriteDir:         absWriteReg,
		AgentYAML:                cfgFiles.Agent,
		AgentsRegistryReadDir:    absAgentsRead,
		AgentsRegistryWriteDir:   absAgentsWrite,
		RemoteRegistriesCfgWrite: absRemoteWrite,
	}
}

// ── Registry helpers ───────────────────────────────────────────────────────

// skillFrontmatter, skillInfo, parseSkillFrontmatter, and
// listRegistrySkills now live in internal/registrymeta. The aliases
// below keep this file readable without re-exporting at every call site.
type (
	skillFrontmatter = registrymeta.Frontmatter
	skillInfo        = registrymeta.SkillInfo
)

var (
	parseSkillFrontmatter = registrymeta.ParseFrontmatter
	listRegistrySkills    = registrymeta.ListSkills
)

// pathLayer returns "local", "user", or "system" based on where dirPath sits
// in the config search chain. Used to label skills and agents in the web UI.
// Delegates to paths.Layer so both `.agents/` and `agents/` are recognised as
// local.
func pathLayer(dirPath string) string {
	return paths.Layer(dirPath)
}

// agentSkillList returns the agent's declared skills, normalised to a non-nil slice.
func agentSkillList(a agent.RuntimeAgentConfig) []string {
	if a.Skills == nil {
		return []string{}
	}
	return a.Skills
}

// agentHasSkillsTool reports whether the agent's tools list includes "Skill".
// For leader, an empty tools list means all tools enabled (including skills).
func agentHasSkillsTool(a agent.RuntimeAgentConfig) bool {
	if a.Name == "leader" {
		return len(a.Tools) == 0 || slices.Contains(a.Tools, "Skill")
	}
	return slices.Contains(a.Tools, "Skill")
}

// readRuntimeAgents re-reads agent.json and returns the resolved agent list.
func readRuntimeAgents(agentYAML string) ([]agent.RuntimeAgentConfig, error) {
	s, err := agent.ResolveRuntimeSettings(agent.Options{
		ConfigPath:       agentYAML,
		ConfigPathStrict: true,
	})
	if err != nil {
		return nil, err
	}
	return s.Agents, nil
}

// validatedAgent looks up an agent by name from the live config.
func validatedAgent(agentYAML, name string) (agent.RuntimeAgentConfig, error) {
	agents, err := readRuntimeAgents(agentYAML)
	if err != nil {
		return agent.RuntimeAgentConfig{}, err
	}
	for _, a := range agents {
		if a.Name == name {
			return a, nil
		}
	}
	return agent.RuntimeAgentConfig{}, fmt.Errorf("unknown agent %q", name)
}

// ── Path safety ────────────────────────────────────────────────────────────

// safeJoin joins base and name, rejecting path traversal attempts.
func safeJoin(base, name string) (string, error) {
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("absolute path not allowed")
	}
	clean := filepath.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path traversal not allowed")
	}
	result := filepath.Join(base, clean)
	base = filepath.Clean(base)
	if result != base && !strings.HasPrefix(result, base+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes base dir")
	}
	return result, nil
}

// ── Archive extraction ─────────────────────────────────────────────────────

func detectArchiveFormat(data []byte) string {
	if len(data) >= 4 && data[0] == 'P' && data[1] == 'K' && data[2] == 0x03 && data[3] == 0x04 {
		return "zip"
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		return "tgz"
	}
	return ""
}

// extractSkillArchive extracts a zip or tar.gz archive to a fresh temp dir,
// validates its structure, and returns (tempDir, skillName).
// The caller must remove tempDir when done (even on success, after installing).
func extractSkillArchive(data []byte) (tempDir, skillName string, err error) {
	format := detectArchiveFormat(data)
	if format == "" {
		return "", "", fmt.Errorf("unsupported format: must be .zip or .tar.gz")
	}

	tmp, err := os.MkdirTemp("", "skill-upload-*")
	if err != nil {
		return "", "", fmt.Errorf("create temp dir: %w", err)
	}
	defer func() {
		if err != nil {
			os.RemoveAll(tmp)
		}
	}()

	var totalUncompressed int64
	entryCount := 0

	writeEntry := func(destPath string, r io.Reader) error {
		entryCount++
		if entryCount > maxUploadEntries {
			return fmt.Errorf("archive exceeds %d entries", maxUploadEntries)
		}
		if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
			return err
		}
		f, err := os.Create(destPath)
		if err != nil {
			return err
		}
		defer f.Close()
		written, err := io.Copy(f, io.LimitReader(r, maxUploadPerFile+1))
		if err != nil {
			return err
		}
		if written > maxUploadPerFile {
			return fmt.Errorf("file exceeds %d MiB uncompressed", maxUploadPerFile>>20)
		}
		totalUncompressed += written
		if totalUncompressed > maxUploadUncompressed {
			return fmt.Errorf("archive exceeds %d MiB uncompressed total", maxUploadUncompressed>>20)
		}
		return nil
	}

	switch format {
	case "zip":
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return "", "", fmt.Errorf("invalid zip: %w", err)
		}
		for _, f := range zr.File {
			if f.Mode()&os.ModeSymlink != 0 {
				continue
			}
			destPath, err := safeJoin(tmp, f.Name)
			if err != nil {
				return "", "", fmt.Errorf("archive entry %q: %w", f.Name, err)
			}
			if f.FileInfo().IsDir() {
				_ = os.MkdirAll(destPath, 0o755)
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return "", "", err
			}
			writeErr := writeEntry(destPath, rc)
			rc.Close()
			if writeErr != nil {
				return "", "", writeErr
			}
		}

	case "tgz":
		gr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return "", "", fmt.Errorf("invalid gzip: %w", err)
		}
		defer gr.Close()
		tr := tar.NewReader(gr)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", "", fmt.Errorf("read tar: %w", err)
			}
			if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
				continue
			}
			destPath, err := safeJoin(tmp, hdr.Name)
			if err != nil {
				return "", "", fmt.Errorf("archive entry %q: %w", hdr.Name, err)
			}
			if hdr.Typeflag == tar.TypeDir {
				_ = os.MkdirAll(destPath, 0o755)
				continue
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			if err := writeEntry(destPath, tr); err != nil {
				return "", "", err
			}
		}
	}

	name, err := detectSkillRoot(tmp)
	if err != nil {
		return "", "", err
	}
	return tmp, name, nil
}

// detectSkillRoot locates and normalises the skill root inside the extracted temp dir.
// Accepted layouts:
//
//	<tmp>/SKILL.md                   (flat; name from frontmatter)
//	<tmp>/<skillname>/SKILL.md       (rooted; name from dir, must match frontmatter)
func detectSkillRoot(tmp string) (string, error) {
	// Flat layout: SKILL.md at top level.
	if data, err := os.ReadFile(filepath.Join(tmp, "SKILL.md")); err == nil {
		fm, err := parseSkillFrontmatter(data)
		if err != nil {
			return "", fmt.Errorf("SKILL.md: %w", err)
		}
		if fm.Name == "" {
			return "", fmt.Errorf("SKILL.md frontmatter must declare 'name'")
		}
		if !skillNameRe.MatchString(fm.Name) {
			return "", fmt.Errorf("skill name %q must match ^[a-z0-9][a-z0-9._-]{0,63}$", fm.Name)
		}
		// Move everything into a named subdir.
		subdir := filepath.Join(tmp, fm.Name)
		if err := os.MkdirAll(subdir, 0o755); err != nil {
			return "", err
		}
		entries, _ := os.ReadDir(tmp)
		for _, e := range entries {
			if e.Name() == fm.Name {
				continue
			}
			_ = os.Rename(filepath.Join(tmp, e.Name()), filepath.Join(subdir, e.Name()))
		}
		return fm.Name, nil
	}

	// Rooted layout: single top-level directory.
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return "", err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) != 1 {
		return "", fmt.Errorf("archive must contain exactly one root directory or a SKILL.md at the top level")
	}
	dirName := dirs[0]
	if !skillNameRe.MatchString(dirName) {
		return "", fmt.Errorf("root directory %q must match the skill name pattern ^[a-z0-9][a-z0-9._-]{0,63}$", dirName)
	}
	data, err := os.ReadFile(filepath.Join(tmp, dirName, "SKILL.md"))
	if err != nil {
		return "", fmt.Errorf("SKILL.md not found inside archive root %q", dirName)
	}
	fm, err := parseSkillFrontmatter(data)
	if err != nil {
		return "", fmt.Errorf("SKILL.md: %w", err)
	}
	if fm.Name != "" && fm.Name != dirName {
		return "", fmt.Errorf("SKILL.md declares name=%q but root directory is named %q — they must match", fm.Name, dirName)
	}
	return dirName, nil
}

// ── Resource listing ───────────────────────────────────────────────────────

// maxListedResources caps how many files collectResources returns.
const maxListedResources = 500

// collectResources returns the relative paths (slash-separated, sorted) of
// every file of the skill directory except SKILL.md, dotfiles, dot-dirs and
// the sidecars omnis keeps beside a skill. Skills keep detail files anywhere
// in their directory (resilientSource serves any of them), not only under
// references/, assets/ and scripts/. At most maxListedResources are returned.
func collectResources(skillDir string) []string {
	out := []string{}
	_ = filepath.WalkDir(skillDir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if p == skillDir {
				return err
			}
			return nil
		}
		if p == skillDir {
			return nil
		}
		if strings.HasPrefix(e.Name(), ".") {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(skillDir, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "SKILL.md" {
			return nil
		}
		if len(out) >= maxListedResources {
			return fs.SkipAll
		}
		out = append(out, rel)
		return nil
	})
	return out
}

// ── Error helper ───────────────────────────────────────────────────────────

func skillsErr(code, msg string) gin.H {
	return gin.H{"error": msg, "code": code}
}

func skillsErrDetail(code, msg string, details gin.H) gin.H {
	return gin.H{"error": msg, "code": code, "details": details}
}

// ── Route registration ─────────────────────────────────────────────────────

func registerSkillsRoutes(rg *gin.RouterGroup, deps skillsDeps) {
	// ── Registry ──────────────────────────────────────────────────────────

	// GET /registry — list all installed skills with linked_in annotation.
	rg.GET("/registry", func(c *gin.Context) {
		skills, err := listRegistrySkills(deps.dirs()...)
		if err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		// Annotate linked_in per skill using agents' declared skills lists.
		agents, _ := readRuntimeAgents(deps.AgentYAML)
		items := make([]skillListItem, 0, len(skills))
		for _, sk := range skills {
			for _, a := range agents {
				if slices.Contains(a.Skills, sk.Name) {
					sk.LinkedIn = append(sk.LinkedIn, a.Name)
				}
			}
			if sk.LinkedIn == nil {
				sk.LinkedIn = []string{}
			}
			layer, shadows := deps.skillLayerOf(sk.Name)
			items = append(items, skillListItem{skillInfo: sk, Layer: layer, Shadows: shadows,
				Deletable: deps.deletable(sk.Name), Requires: skillRequires(sk.Name)})
		}
		c.JSON(http.StatusOK, gin.H{"skills": items})
	})

	// POST /registry/upload — upload a zip or tar.gz archive. Registered before
	// the /:name wildcard so Gin's static-beats-wildcard priority applies.
	rg.POST("/registry/upload", func(c *gin.Context) {
		// Enforce size before multipart parsing.
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadCompressed+1)
		file, header, err := c.Request.FormFile("file")
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				c.JSON(http.StatusRequestEntityTooLarge,
					skillsErr("TOO_LARGE", fmt.Sprintf("upload exceeds %d MiB", maxUploadCompressed>>20)))
				return
			}
			c.JSON(http.StatusBadRequest, skillsErr("BAD_REQUEST", "missing 'file' field in multipart form"))
			return
		}
		defer file.Close()
		if header.Size > maxUploadCompressed {
			c.JSON(http.StatusRequestEntityTooLarge,
				skillsErr("TOO_LARGE", fmt.Sprintf("upload exceeds %d MiB", maxUploadCompressed>>20)))
			return
		}
		data, err := io.ReadAll(io.LimitReader(file, maxUploadCompressed+1))
		if err != nil {
			c.JSON(http.StatusBadRequest, skillsErr("READ_ERROR", err.Error()))
			return
		}
		overwrite := c.Query("overwrite") == "1"

		tmp, name, err := extractSkillArchive(data)
		if err != nil {
			c.JSON(http.StatusBadRequest, skillsErr("EXTRACT_ERROR", err.Error()))
			return
		}
		defer os.RemoveAll(tmp)

		target := filepath.Join(deps.RegistryWriteDir, name)
		existing := deps.findSkillDir(name)
		if existing != "" && deps.isAboveWriteDir(existing) {
			// The upload would land below a copy that keeps winning: refuse
			// rather than write something that silently never applies.
			c.JSON(http.StatusConflict,
				skillsErr("NAME_SHADOWED", fmt.Sprintf("skill %q is defined in a higher-precedence directory (%s); an upload would not replace it", name, existing)))
			return
		}
		_, statErr := os.Stat(target)
		if (statErr == nil || existing != "") && !overwrite {
			// Any layer counts: an upload must never shadow a shipped or
			// plugin skill of the same name without the user's say-so.
			c.JSON(http.StatusConflict,
				skillsErr("NAME_TAKEN", fmt.Sprintf("skill %q already exists; add ?overwrite=1 to replace", name)))
			return
		}
		if err := os.MkdirAll(deps.RegistryWriteDir, 0o755); err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		if overwrite {
			old := target + fmt.Sprintf(".old-%d", time.Now().UnixNano())
			_ = os.Rename(target, old)
			defer os.RemoveAll(old)
		}
		if err := os.Rename(filepath.Join(tmp, name), target); err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		c.JSON(http.StatusCreated, gin.H{"name": name})
	})

	// GET /registry/:name — get SKILL.md content + resource listing.
	rg.GET("/registry/:name", func(c *gin.Context) {
		name := c.Param("name")
		if !skillNameRe.MatchString(name) {
			c.JSON(http.StatusBadRequest, skillsErr("NAME_INVALID", "invalid skill name"))
			return
		}
		skillDir := deps.findSkillDir(name)
		if skillDir == "" {
			c.JSON(http.StatusNotFound, skillsErr("NOT_FOUND", "skill not found"))
			return
		}
		skillMD := filepath.Join(skillDir, "SKILL.md")
		data, err := os.ReadFile(skillMD)
		if err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		st, _ := os.Stat(skillMD)
		fm, _ := parseSkillFrontmatter(data)
		var mtime time.Time
		if st != nil {
			mtime = st.ModTime()
		}
		// Collect agents that declare this skill.
		agents, _ := readRuntimeAgents(deps.AgentYAML)
		var linkedIn []string
		for _, a := range agents {
			if slices.Contains(a.Skills, name) {
				linkedIn = append(linkedIn, a.Name)
			}
		}
		if linkedIn == nil {
			linkedIn = []string{}
		}
		layer, shadows := deps.skillLayerOf(name)
		detail := gin.H{
			"name":        firstNonEmpty(fm.Name, name),
			"description": fm.Description,
			"author":      fm.Author(),
			"tags":        fm.Tags(),
			"metadata":    fm.Metadata,
			"content":     string(data),
			"mtime":       mtime,
			"resources":   collectResources(skillDir),
			"linked_in":   linkedIn,
			"layer":       layer,
			"deletable":   deps.deletable(name),
		}
		if shadows {
			detail["shadows"] = true
		}
		if reqs := skillRequires(name); reqs != nil {
			detail["requires"] = reqs
		}
		c.JSON(http.StatusOK, detail)
	})

	// POST /registry — create a new skill with an empty SKILL.md skeleton.
	rg.POST("/registry", func(c *gin.Context) {
		var req struct {
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, skillsErr("BAD_REQUEST", "invalid JSON body"))
			return
		}
		name := strings.TrimSpace(req.Name)
		if !skillNameRe.MatchString(name) {
			c.JSON(http.StatusBadRequest, skillsErr("NAME_INVALID", "skill name must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
			return
		}
		skillDir := filepath.Join(deps.RegistryWriteDir, name)
		_, statErr := os.Stat(skillDir)
		if statErr == nil || deps.findSkillDir(name) != "" {
			// A skill of that name in any layer: creating would replace it
			// (or shadow it) with an empty skeleton.
			c.JSON(http.StatusConflict, skillsErr("NAME_TAKEN", fmt.Sprintf("skill %q already exists", name)))
			return
		}
		content := strings.TrimSpace(req.Content)
		if content == "" {
			content = fmt.Sprintf("---\nname: %s\ndescription: \n---\n\n# %s\n", name, name)
		}
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		c.JSON(http.StatusCreated, gin.H{"name": name})
	})

	// PUT /registry/:name — update SKILL.md content (optimistic concurrency via mtime).
	rg.PUT("/registry/:name", func(c *gin.Context) {
		name := c.Param("name")
		if !skillNameRe.MatchString(name) {
			c.JSON(http.StatusBadRequest, skillsErr("NAME_INVALID", "invalid skill name"))
			return
		}
		var req struct {
			Content string     `json:"content"`
			MTime   *time.Time `json:"mtime,omitempty"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, skillsErr("BAD_REQUEST", "invalid JSON body"))
			return
		}
		// Find skill in read chain (may be in .agents/skills/ or registry/skills/).
		sourceDir := deps.findSkillDir(name)
		if sourceDir == "" {
			c.JSON(http.StatusNotFound, skillsErr("NOT_FOUND", "skill not found"))
			return
		}
		readSkillMD := filepath.Join(sourceDir, "SKILL.md")
		if status, body := checkMtime(readSkillMD, req.MTime); status != 0 {
			c.JSON(status, body)
			return
		}
		// Always write to home-anchored registry (fork-on-first-edit).
		writeDir := filepath.Join(deps.RegistryWriteDir, name)
		writeSkillMD := filepath.Join(writeDir, "SKILL.md")
		if filepath.Clean(sourceDir) == filepath.Clean(writeDir) || deps.isAboveWriteDir(sourceDir) {
			// The winning copy is the user's own, or sits above the write dir
			// (a fork would be shadowed): edit it in place.
			writeSkillMD = readSkillMD
			if err := atomicWriteFile(writeSkillMD, []byte(req.Content)); err != nil {
				c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
				return
			}
		} else {
			// Fork a skill from a lower layer: carry its whole directory
			// (references, scripts, root-level files) into a temp dir, then
			// move it into place only when complete.
			if err := os.MkdirAll(deps.RegistryWriteDir, 0o755); err != nil {
				c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
				return
			}
			tmp, err := os.MkdirTemp(deps.RegistryWriteDir, ".tmp-"+name+"-")
			if err != nil {
				c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
				return
			}
			defer os.RemoveAll(tmp)
			_ = os.Chmod(tmp, 0o755)
			if err := copySkillDir(sourceDir, tmp); err != nil {
				c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
				return
			}
			tmpMD := filepath.Join(tmp, "SKILL.md")
			_ = os.Remove(tmpMD)
			if err := os.WriteFile(tmpMD, []byte(req.Content), 0o644); err != nil {
				c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
				return
			}
			// Never remove a dir we did not create: a concurrent fork (or the
			// user's own files) may already be there.
			conflict := func() {
				body := gin.H{"error": "file changed on disk since it was loaded"}
				if st, err := os.Stat(writeSkillMD); err == nil {
					body["mtime"] = st.ModTime()
				}
				c.JSON(http.StatusConflict, body)
			}
			if _, err := os.Stat(writeSkillMD); err == nil {
				conflict()
				return
			}
			if _, err := os.Stat(writeDir); err == nil {
				// A dir with no SKILL.md (stray files): only an empty one can be replaced.
				if err := os.Remove(writeDir); err != nil {
					conflict()
					return
				}
			}
			if err := os.Rename(tmp, writeDir); err != nil {
				if errors.Is(err, syscall.EEXIST) || errors.Is(err, syscall.ENOTEMPTY) {
					conflict()
					return
				}
				c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
				return
			}
		}
		st, _ := os.Stat(writeSkillMD)
		var mtime time.Time
		if st != nil {
			mtime = st.ModTime()
		}
		c.JSON(http.StatusOK, gin.H{"name": name, "mtime": mtime})
	})

	// DELETE /registry/:name — delete a skill; refuse if still linked unless ?force=1.
	rg.DELETE("/registry/:name", func(c *gin.Context) {
		name := c.Param("name")
		if !skillNameRe.MatchString(name) {
			c.JSON(http.StatusBadRequest, skillsErr("NAME_INVALID", "invalid skill name"))
			return
		}
		skillDir := deps.findSkillDir(name)
		if skillDir == "" {
			c.JSON(http.StatusNotFound, skillsErr("NOT_FOUND", "skill not found"))
			return
		}
		userCopy := filepath.Join(deps.RegistryWriteDir, name)
		if _, err := os.Stat(userCopy); err != nil {
			c.JSON(http.StatusConflict, skillsErr("NOT_IN_USER_LAYER",
				fmt.Sprintf("this skill lives in %s, which omnis never deletes from; there is no user copy to delete", skillDir)))
			return
		}
		force := c.Query("force") == "1"
		// Reverting a fork leaves the lower-layer skill in place, so agents keep it.
		if !deps.heldElsewhere(name) {
			agents, _ := readRuntimeAgents(deps.AgentYAML)
			var linkedAgents []string
			for _, a := range agents {
				if slices.Contains(a.Skills, name) {
					linkedAgents = append(linkedAgents, a.Name)
				}
			}
			if len(linkedAgents) > 0 && !force {
				// would_empty names the agents whose explicit list is exactly
				// this skill: a forced delete would be refused for them, so
				// the UI can say so instead of offering a doomed retry.
				wouldEmpty := []string{}
				for _, a := range agents {
					if len(a.Skills) == 1 && a.Skills[0] == name {
						wouldEmpty = append(wouldEmpty, a.Name)
					}
				}
				c.JSON(http.StatusConflict, skillsErrDetail("LINKED_IN_AGENTS",
					"skill is still used by one or more agents",
					gin.H{"agents": linkedAgents, "would_empty": wouldEmpty}))
				return
			}
			if len(linkedAgents) > 0 {
				// force=1: unlink every agent and move the skill dir aside as
				// one transaction; a refusal or any failure changes nothing.
				userDir := filepath.Join(deps.RegistryWriteDir, name)
				aside := filepath.Join(deps.RegistryWriteDir, fmt.Sprintf(".del-%s-%d", name, time.Now().UnixNano()))
				changed, emptied, err := unlinkSkill(name, linkedAgents, func() error { return os.Rename(userDir, aside) })
				switch {
				case errors.Is(err, errSkillsWouldBeEmpty):
					c.JSON(http.StatusConflict, skillsErrDetail("SKILLS_WOULD_BE_EMPTY",
						fmt.Sprintf("cannot unlink %q from %s: %v", name, strings.Join(emptied, ", "), errSkillsWouldBeEmpty),
						gin.H{"agents": emptied}))
					return
				case err != nil:
					c.JSON(http.StatusInternalServerError, skillsErr("CONFIG_ERROR",
						fmt.Sprintf("cannot unlink %q: %v; nothing was changed", name, err)))
					return
				}
				_ = os.RemoveAll(aside)
				if len(changed) > 0 {
					agent.RequestReload()
				}
				c.Status(http.StatusNoContent)
				return
			}
		}
		// Delete from the home-anchored write dir only (never delete from dev checkout).
		if err := os.RemoveAll(filepath.Join(deps.RegistryWriteDir, name)); err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		c.Status(http.StatusNoContent)
	})

	// ── Agent skill assignments ────────────────────────────────────────────

	// GET /agents — list all agents with their declared skills.
	rg.GET("/agents", func(c *gin.Context) {
		agents, err := readRuntimeAgents(deps.AgentYAML)
		if err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("CONFIG_ERROR", err.Error()))
			return
		}
		type agentSkillInfo struct {
			Name          string   `json:"name"`
			HasSkillsTool bool     `json:"has_skills_tool"`
			Skills        []string `json:"skills"`
		}
		out := make([]agentSkillInfo, 0, len(agents))
		for _, a := range agents {
			out = append(out, agentSkillInfo{
				Name:          a.Name,
				HasSkillsTool: agentHasSkillsTool(a),
				Skills:        agentSkillList(a),
			})
		}
		c.JSON(http.StatusOK, gin.H{"agents": out})
	})

	// POST /agents/:agent/skills/:name — add a skill to an agent's list.
	rg.POST("/agents/:agent/skills/:name", func(c *gin.Context) {
		agentName := c.Param("agent")
		skillName := c.Param("name")
		if !skillNameRe.MatchString(skillName) {
			c.JSON(http.StatusBadRequest, skillsErr("NAME_INVALID", "invalid skill name"))
			return
		}
		if _, err := validatedAgent(deps.AgentYAML, agentName); err != nil {
			c.JSON(http.StatusNotFound, skillsErr("AGENT_NOT_FOUND", err.Error()))
			return
		}
		if deps.findSkillDir(skillName) == "" {
			c.JSON(http.StatusNotFound, skillsErr("NOT_FOUND",
				fmt.Sprintf("skill %q not found in registry", skillName)))
			return
		}
		added, err := linkSkills(agentName, skillName)
		if errors.Is(err, errAgentSeesAllSkills) {
			c.JSON(http.StatusConflict, skillsErrDetail("ALL_SKILLS",
				fmt.Sprintf("cannot link %q to %s: %v", skillName, agentName, err), gin.H{"agents": []string{agentName}}))
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("CONFIG_ERROR", err.Error()))
			return
		}
		if len(added) > 0 {
			agent.RequestReload()
		}
		c.Status(http.StatusNoContent)
	})

	// DELETE /agents/:agent/skills/:name — remove a skill from an agent's list.
	rg.DELETE("/agents/:agent/skills/:name", func(c *gin.Context) {
		agentName := c.Param("agent")
		skillName := c.Param("name")
		if !skillNameRe.MatchString(skillName) {
			c.JSON(http.StatusBadRequest, skillsErr("NAME_INVALID", "invalid skill name"))
			return
		}
		if _, err := validatedAgent(deps.AgentYAML, agentName); err != nil {
			c.JSON(http.StatusNotFound, skillsErr("AGENT_NOT_FOUND", err.Error()))
			return
		}
		changed, _, err := unlinkSkill(skillName, []string{agentName}, nil)
		if errors.Is(err, errSkillsWouldBeEmpty) {
			c.JSON(http.StatusConflict, skillsErrDetail("SKILLS_WOULD_BE_EMPTY",
				fmt.Sprintf("cannot unlink %q from %s: %v", skillName, agentName, err), gin.H{"agents": []string{agentName}}))
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("CONFIG_ERROR", err.Error()))
			return
		}
		if len(changed) > 0 {
			agent.RequestReload()
		}
		c.Status(http.StatusNoContent)
	})

	// ── Remote registries ─────────────────────────────────────────────────
	registerRemoteRegistryRoutes(rg, func() string {
		// Re-resolve every request so a save into $OMNIS_HOME on the
		// previous request is visible immediately, without restart.
		p, _ := filepath.Abs(paths.FindConfig("remote_registries.json"))
		return p
	}, deps.RemoteRegistriesCfgWrite, deps.installedSkillDirs, deps.RegistryWriteDir)

	// POST /agents/:agent/skills — bulk action: body {"action":"all"} or {"action":"none"}.
	rg.POST("/agents/:agent/skills", func(c *gin.Context) {
		agentName := c.Param("agent")
		var req struct {
			Action string `json:"action"` // "all" | "none"
		}
		if err := c.ShouldBindJSON(&req); err != nil || (req.Action != "all" && req.Action != "none") {
			c.JSON(http.StatusBadRequest, skillsErr("BAD_REQUEST", `body must be {"action":"all"} or {"action":"none"}`))
			return
		}
		if _, err := validatedAgent(deps.AgentYAML, agentName); err != nil {
			c.JSON(http.StatusNotFound, skillsErr("AGENT_NOT_FOUND", err.Error()))
			return
		}

		if req.Action == "none" {
			// An empty skills list means every skill at runtime, so "none"
			// cannot be expressed as a list: refuse rather than grant all.
			entry, err := configedit.MergedAgentEntry(agentName)
			if err != nil {
				c.JSON(http.StatusInternalServerError, skillsErr("CONFIG_ERROR", err.Error()))
				return
			}
			if len(configedit.AgentSkills(entry)) == 0 {
				c.JSON(http.StatusOK, gin.H{"removed": []string{}})
				return
			}
			c.JSON(http.StatusConflict, skillsErrDetail("SKILLS_WOULD_BE_EMPTY",
				fmt.Sprintf("cannot unlink every skill from %s: %v", agentName, errSkillsWouldBeEmpty),
				gin.H{"agents": []string{agentName}}))
			return
		}

		// action == "all": add every registry skill to the agent's list.
		skillsList, err := listRegistrySkills(deps.dirs()...)
		if err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("FS_ERROR", err.Error()))
			return
		}
		linked := make([]string, 0, len(skillsList))
		for _, sk := range skillsList {
			linked = append(linked, sk.Name)
		}
		added, err := linkSkills(agentName, linked...)
		if errors.Is(err, errAgentSeesAllSkills) {
			c.JSON(http.StatusConflict, skillsErrDetail("ALL_SKILLS",
				fmt.Sprintf("cannot link skills to %s: %v", agentName, err), gin.H{"agents": []string{agentName}}))
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, skillsErr("CONFIG_ERROR", err.Error()))
			return
		}
		if len(added) > 0 {
			agent.RequestReload()
		}
		c.JSON(http.StatusOK, gin.H{"linked": linked})
	})
}

// skillReadDirs is the full ordered list of skill read directories (absolute):
// the skill search chain, or only OMNIS_SKILLS_REGISTRY_DIR when it is set.
// Cheap and side-effect free, so routes call it per request.
func skillReadDirs() []string {
	allDirs := paths.SkillsAllSearchDirs()
	if v := os.Getenv("OMNIS_SKILLS_REGISTRY_DIR"); v != "" {
		// When the env var overrides the registry dir, only that dir is used.
		allDirs = []string{v}
	}
	var out []string
	for _, d := range allDirs {
		if abs, err := filepath.Abs(d); err == nil {
			out = append(out, abs)
		}
	}
	return out
}

// installedSkillDirs lists, per request, every directory an installed skill
// may live in: the live skill search chain plus the dirs resolved at start
// and the install target. Re-resolving matters because the browse route's
// Installed flag used to read a directory picked once at start, so a skill
// installed into a registry dir created later read "not installed" until a
// restart.
func (d skillsDeps) installedSkillDirs() []string {
	seen := map[string]bool{}
	var out []string
	add := func(dirs ...string) {
		for _, p := range dirs {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	add(skillReadDirs()...)
	add(d.RegistryWriteDir, d.RegistryDir)
	add(d.RegistryAllDirs...)
	return out
}
