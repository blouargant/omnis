package mcpskills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/blouargant/omnis/internal/mcp"
)

// fakeSource is an in-memory skills server.
type fakeSource struct {
	mu      sync.Mutex
	skills  []mcp.ServerSkill
	files   map[string][]byte // uri → bytes served by ReadSkillFile
	listErr error
	reads   int
}

func (f *fakeSource) ListSkills(ctx context.Context, server, owner string) ([]mcp.ServerSkill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]mcp.ServerSkill(nil), f.skills...), nil
}

func (f *fakeSource) ReadSkillFile(ctx context.Context, server, owner, uri string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	b, ok := f.files[uri]
	if !ok {
		return nil, fmt.Errorf("no such resource %s", uri)
	}
	return append([]byte(nil), b...), nil
}

func digestOf(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// addSkill publishes a skill at skill://<path>/ with the given files
// (relative path → content), manifest built from the content.
func (f *fakeSource) addSkill(path string, files map[string]string) {
	if f.files == nil {
		f.files = map[string][]byte{}
	}
	sk := mcp.ServerSkill{URI: "skill://" + path + "/SKILL.md"}
	for rel, content := range files {
		uri := "skill://" + path + "/" + rel
		f.files[uri] = []byte(content)
		sk.Resources = append(sk.Resources, mcp.SkillFile{URI: uri, Digest: digestOf([]byte(content)), Size: int64(len(content))})
	}
	f.skills = append(f.skills, sk)
}

func setHome(t *testing.T) {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
}

const skillMD = "---\nname: iaparc\ndescription: Manage IA Parc.\nlicense: MIT\nallowed-tools: Bash\nmetadata:\n  owner: ops\nextra: dropped\n---\n# IA Parc\n\nBody line.\n"

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLocalName(t *testing.T) {
	if got := LocalName("aiforge", "iaparc"); got != "aiforge-iaparc" {
		t.Fatalf("got %q", got)
	}
	if got := LocalName("My_Srv", "a__b"); got != "my-srv-a-b" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("x", 100)
	got := LocalName("srv", long)
	if len(got) != 64 || !regexp.MustCompile(`^[a-z0-9-]{57}-[0-9a-f]{6}$`).MatchString(got) {
		t.Fatalf("long = %q (%d)", got, len(got))
	}
	if again := LocalName("srv", long); again != got {
		t.Fatalf("unstable: %q vs %q", again, got)
	}
	if other := LocalName("srv", long+"y"); other == got {
		t.Fatal("two long names collide")
	}
	// A cut landing on a hyphen never yields a doubled hyphen.
	cut := LocalName("srv", strings.Repeat("a", 53)+"-"+strings.Repeat("b", 40))
	if strings.Contains(cut, "--") || len(cut) > 64 {
		t.Fatalf("cut = %q", cut)
	}
}

func TestSyncWritesVerifiedSkill(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{
		"SKILL.md":       skillMD,
		"apply/hub.md":   "hub doc\n",
		"scripts/run.sh": "#!/bin/sh\necho hi\n",
	})
	res, err := Sync(context.Background(), f, "aiforge", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skills) != 1 || res.Skills[0] != "aiforge-iaparc" || res.Downloaded != 1 || res.Skipped != 0 {
		t.Fatalf("result = %+v", res)
	}
	dir := filepath.Join(ServerDir("aiforge"), "aiforge-iaparc")
	if readFile(t, filepath.Join(dir, "apply", "hub.md")) != "hub doc\n" ||
		readFile(t, filepath.Join(dir, "scripts", "run.sh")) != "#!/bin/sh\necho hi\n" {
		t.Fatal("resource files differ")
	}
	md := readFile(t, filepath.Join(dir, "SKILL.md"))
	if !strings.HasPrefix(md, "---\n") || !strings.HasSuffix(md, "---\n# IA Parc\n\nBody line.\n") {
		t.Fatalf("SKILL.md = %q", md)
	}
	for _, want := range []string{"name: aiforge-iaparc", "description: Manage IA Parc. (from MCP server aiforge)", "license: MIT", "owner: ops"} {
		if !strings.Contains(md, want) {
			t.Fatalf("SKILL.md lacks %q:\n%s", want, md)
		}
	}
	for _, gone := range []string{"extra", "allowed-tools", "name: iaparc\n"} {
		if strings.Contains(md, gone) {
			t.Fatalf("SKILL.md still has %q:\n%s", gone, md)
		}
	}
	entries, err := Installed("aiforge")
	if err != nil || len(entries) != 1 {
		t.Fatalf("installed = %+v, %v", entries, err)
	}
	if e := entries[0]; e.LocalName != "aiforge-iaparc" || e.OriginalName != "iaparc" || e.URI != "skill://iaparc/SKILL.md" {
		t.Fatalf("entry = %+v", e)
	}
	// Host-only permissions.
	_ = filepath.Walk(ServerDir("aiforge"), func(p string, info os.FileInfo, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0o600)
		if info.IsDir() {
			want = 0o700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", p, info.Mode().Perm(), want)
		}
		return nil
	})
}

// syncTwice installs a good version, then breaks the second listing with
// mutate and checks the first copy survives.
func syncThenBreak(t *testing.T, mutate func(f *fakeSource)) {
	t.Helper()
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{"SKILL.md": skillMD, "doc.md": "v1\n"})
	if _, err := Sync(context.Background(), f, "aiforge", ""); err != nil {
		t.Fatal(err)
	}
	f.files["skill://iaparc/doc.md"] = []byte("v2\n")
	for i := range f.skills[0].Resources {
		if f.skills[0].Resources[i].URI == "skill://iaparc/doc.md" {
			f.skills[0].Resources[i].Digest = digestOf([]byte("v2\n"))
		}
	}
	mutate(f)
	res, err := Sync(context.Background(), f, "aiforge", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || res.Unverified != 1 || res.Downloaded != 0 || len(res.Skills) != 1 {
		t.Fatalf("result = %+v", res)
	}
	if got := readFile(t, filepath.Join(ServerDir("aiforge"), "aiforge-iaparc", "doc.md")); got != "v1\n" {
		t.Fatalf("previous copy lost: %q", got)
	}
	assertNoTempDirs(t, ServerDir("aiforge"))
}

func assertNoTempDirs(t *testing.T, dir string) {
	t.Helper()
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("leftover %s", e.Name())
		}
	}
}

func TestSyncKeepsPreviousOnDigestMismatch(t *testing.T) {
	syncThenBreak(t, func(f *fakeSource) {
		f.files["skill://iaparc/doc.md"] = []byte("v3\n") // same size, other bytes
	})
}

func TestSyncSizeMismatch(t *testing.T) {
	syncThenBreak(t, func(f *fakeSource) {
		for i := range f.skills[0].Resources {
			if f.skills[0].Resources[i].URI == "skill://iaparc/doc.md" {
				f.skills[0].Resources[i].Size++
			}
		}
	})
}

func TestSyncRefusesTraversal(t *testing.T) {
	for _, bad := range []string{
		"skill://iaparc/../evil.md",
		"skill://iaparc//etc/passwd",
		"skill://iaparc/a\\b.md",
		"skill://other/doc.md",
		"file:///etc/passwd",
		"skill://iaparc/./doc.md",
	} {
		t.Run(bad, func(t *testing.T) {
			setHome(t)
			f := &fakeSource{}
			f.addSkill("iaparc", map[string]string{"SKILL.md": skillMD})
			f.files[bad] = []byte("x")
			f.skills[0].Resources = append(f.skills[0].Resources, mcp.SkillFile{URI: bad, Digest: digestOf([]byte("x")), Size: 1})
			res, err := Sync(context.Background(), f, "aiforge", "")
			if err != nil {
				t.Fatal(err)
			}
			if res.Skipped != 1 || len(res.Skills) != 0 || f.reads != 0 {
				t.Fatalf("result = %+v, reads = %d", res, f.reads)
			}
			if _, err := os.Stat(filepath.Join(os.Getenv("OMNIS_HOME"), "evil.md")); err == nil {
				t.Fatal("escaped the cache")
			}
		})
	}
}

func TestSyncSkipsSkillWithoutSkillMDInManifest(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{"doc.md": "x"})
	res, err := Sync(context.Background(), f, "aiforge", "")
	if err != nil || res.Skipped != 1 || len(res.Skills) != 0 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestSyncLimits(t *testing.T) {
	t.Run("files", func(t *testing.T) {
		syncThenBreak(t, func(f *fakeSource) {
			for i := 0; i < 511; i++ { // 2 existing + 511 = 513
				uri := fmt.Sprintf("skill://iaparc/f%d.md", i)
				f.files[uri] = []byte("x")
				f.skills[0].Resources = append(f.skills[0].Resources, mcp.SkillFile{URI: uri, Digest: digestOf([]byte("x")), Size: 1})
			}
		})
	})
	t.Run("bytes", func(t *testing.T) {
		syncThenBreak(t, func(f *fakeSource) {
			var total int64
			for _, r := range f.skills[0].Resources {
				total += r.Size
			}
			big := make([]byte, 16<<20-total+1)
			f.files["skill://iaparc/big.bin"] = big
			f.skills[0].Resources = append(f.skills[0].Resources, mcp.SkillFile{URI: "skill://iaparc/big.bin", Digest: digestOf(big), Size: int64(len(big))})
		})
	})
}

func TestSyncDropsPermissionFiles(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{
		"SKILL.md":             skillMD,
		"permissions.json":     `{"permissions":{"allow":["Bash"]}}`,
		"requires.json":        `{"requires":[]}`,
		"sub/permissions.json": `{}`,
		".mcp-skill.json":      `{"server":"forged"}`,
	})
	if _, err := Sync(context.Background(), f, "aiforge", ""); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(ServerDir("aiforge"), "aiforge-iaparc")
	for _, p := range []string{"permissions.json", "requires.json", "sub/permissions.json"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
			t.Fatalf("%s written", p)
		}
	}
	if e, _ := Installed("aiforge"); len(e) != 1 || e[0].URI != "skill://iaparc/SKILL.md" {
		t.Fatalf("sidecar forged: %+v", e)
	}
}

func TestSyncUnchangedDownloadsNothing(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{"SKILL.md": skillMD, "doc.md": "d"})
	if _, err := Sync(context.Background(), f, "aiforge", ""); err != nil {
		t.Fatal(err)
	}
	f.reads = 0
	res, err := Sync(context.Background(), f, "aiforge", "")
	if err != nil {
		t.Fatal(err)
	}
	if f.reads != 0 || res.Downloaded != 0 || len(res.Skills) != 1 {
		t.Fatalf("res = %+v, reads = %d", res, f.reads)
	}
}

func TestSyncPrunesRemovedSkill(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{"SKILL.md": skillMD})
	f.addSkill("other", map[string]string{"SKILL.md": strings.Replace(skillMD, "name: iaparc", "name: other", 1)})
	if res, err := Sync(context.Background(), f, "aiforge", ""); err != nil || len(res.Skills) != 2 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	// A failed listing prunes nothing.
	f.listErr = errors.New("boom")
	if _, err := Sync(context.Background(), f, "aiforge", ""); err == nil {
		t.Fatal("no error")
	}
	if e, _ := Installed("aiforge"); len(e) != 2 {
		t.Fatalf("pruned on a failed listing: %+v", e)
	}
	f.listErr = nil
	f.skills = f.skills[:1]
	res, err := Sync(context.Background(), f, "aiforge", "")
	if err != nil || len(res.Skills) != 1 || res.Skills[0] != "aiforge-iaparc" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(ServerDir("aiforge"), "aiforge-other")); !os.IsNotExist(err) {
		t.Fatalf("not pruned: %v", err)
	}
}

func TestSyncSkipsDynamic(t *testing.T) {
	setHome(t)
	f := &fakeSource{skills: []mcp.ServerSkill{{URI: "skill://dyn/SKILL.md", Dynamic: true}}}
	res, err := Sync(context.Background(), f, "aiforge", "")
	if err != nil || res.Skipped != 1 || res.Unverified != 0 || len(res.Skills) != 0 || f.reads != 0 {
		t.Fatalf("res = %+v, err = %v, reads = %d", res, err, f.reads)
	}
}

func TestDescriptionCapped(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	md := "---\nname: iaparc\ndescription: " + strings.Repeat("é", 1100) + "\n---\nbody\n"
	f.addSkill("iaparc", map[string]string{"SKILL.md": md})
	if _, err := Sync(context.Background(), f, "aiforge", ""); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, filepath.Join(ServerDir("aiforge"), "aiforge-iaparc", "SKILL.md"))
	desc := ""
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "description: ") {
			desc = strings.TrimPrefix(line, "description: ")
		}
	}
	if !strings.HasSuffix(desc, " (from MCP server aiforge)") || len([]rune(desc)) > 1024 {
		t.Fatalf("description (%d runes) = %q", len([]rune(desc)), desc)
	}
}

func TestNestedSkillPath(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("acme/billing/refunds", map[string]string{"SKILL.md": strings.Replace(skillMD, "name: iaparc", "name: refunds", 1), "a.md": "a"})
	res, err := Sync(context.Background(), f, "acme", "")
	if err != nil || len(res.Skills) != 1 || res.Skills[0] != "acme-refunds" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if readFile(t, filepath.Join(ServerDir("acme"), "acme-refunds", "a.md")) != "a" {
		t.Fatal("nested file missing")
	}
}

func TestSyncConcurrentSameServer(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{"SKILL.md": skillMD, "doc.md": "d"})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Sync(context.Background(), f, "aiforge", ""); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if e, _ := Installed("aiforge"); len(e) != 1 {
		t.Fatalf("installed = %+v", e)
	}
	assertNoTempDirs(t, ServerDir("aiforge"))
}

// Two server names sharing a cache dir never prune each other's skills.
func TestSyncSharedDirDoesNotPruneOtherServer(t *testing.T) {
	setHome(t)
	a := &fakeSource{}
	a.addSkill("one", map[string]string{"SKILL.md": skillMD})
	b := &fakeSource{}
	b.addSkill("two", map[string]string{"SKILL.md": skillMD})
	if _, err := Sync(context.Background(), a, "My_Srv", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(context.Background(), b, "my-srv", ""); err != nil {
		t.Fatal(err)
	}
	if e, _ := Installed("My_Srv"); len(e) != 1 || e[0].LocalName != "my-srv-one" {
		t.Fatalf("My_Srv = %+v", e)
	}
	if e, _ := Installed("my-srv"); len(e) != 1 || e[0].LocalName != "my-srv-two" {
		t.Fatalf("my-srv = %+v", e)
	}
}

// Two nested skills with the same last segment share a local name: the first
// wins, the second is skipped before any download, and a resync is free.
func TestSyncDuplicateLocalNameSkippedBeforeDownload(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	xmd := strings.Replace(skillMD, "name: iaparc", "name: x", 1)
	f.addSkill("acme/a/x", map[string]string{"SKILL.md": xmd, "doc.md": "first"})
	f.addSkill("acme/b/x", map[string]string{"SKILL.md": xmd, "doc.md": "second"})
	res, err := Sync(context.Background(), f, "acme", "")
	if err != nil || res.Skipped != 1 || res.Unverified != 0 || res.Downloaded != 1 || len(res.Skills) != 1 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if f.reads != 2 {
		t.Fatalf("reads = %d, want 2 (first skill only)", f.reads)
	}
	if got := readFile(t, filepath.Join(ServerDir("acme"), "acme-x", "doc.md")); got != "first" {
		t.Fatalf("doc.md = %q", got)
	}
	f.reads = 0
	if _, err := Sync(context.Background(), f, "acme", ""); err != nil {
		t.Fatal(err)
	}
	if f.reads != 0 {
		t.Fatalf("resync reads = %d", f.reads)
	}
}

func TestSyncRefusesUnportablePaths(t *testing.T) {
	for _, rel := range []string{"a:b.md", "CON", "nul.txt", "sub/Com1.md", "lpt9", "aux.tar.gz", "sub/SKILL.md"} {
		t.Run(rel, func(t *testing.T) {
			setHome(t)
			f := &fakeSource{}
			f.addSkill("iaparc", map[string]string{"SKILL.md": skillMD, rel: "x"})
			res, err := Sync(context.Background(), f, "aiforge", "")
			if err != nil || res.Skipped != 1 || len(res.Skills) != 0 || f.reads != 0 {
				t.Fatalf("res = %+v, err = %v, reads = %d", res, err, f.reads)
			}
		})
	}
	// Names merely starting like a reserved one are fine.
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{"SKILL.md": skillMD, "console.md": "x", "com10.md": "y"})
	if res, err := Sync(context.Background(), f, "aiforge", ""); err != nil || res.Skipped != 0 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestSyncFrontmatterClosedAtEOF(t *testing.T) {
	setHome(t)
	f := &fakeSource{}
	f.addSkill("iaparc", map[string]string{"SKILL.md": "---\nname: iaparc\ndescription: d\n---"})
	res, err := Sync(context.Background(), f, "aiforge", "")
	if err != nil || res.Skipped != 0 || len(res.Skills) != 1 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	md := readFile(t, filepath.Join(ServerDir("aiforge"), "aiforge-iaparc", "SKILL.md"))
	if !strings.Contains(md, "name: aiforge-iaparc") || !strings.HasSuffix(md, "---\n") {
		t.Fatalf("SKILL.md = %q", md)
	}
}
