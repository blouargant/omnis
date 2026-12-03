package permissions

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func loadPerm(t *testing.T, dir, name, body string) *Config {
	t.Helper()
	cfg, err := Load(writePerm(t, dir, name, body))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func ruleStrings(rs []Rule) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		b, _ := json.Marshal(r)
		out = append(out, string(b))
	}
	return out
}

// An overlay's allow_removed drops a lower layer's rule by deep-equal identity.
func TestMergeAppliesRemovedRules(t *testing.T) {
	dir := t.TempDir()
	base := loadPerm(t, dir, "base.json", `{"permissions":{"allow":["Bash(ls *)",{"regex":"x","tools":["Bash"]},"Bash(make *)"]}}`)
	over := loadPerm(t, dir, "over.json", `{"permissions":{"allow":["Read"],"allow_removed":["Bash(ls *)","Bash(make *)"]}}`)
	m := Merge(base, over)
	got := strings.Join(ruleStrings(m.Permissions.Allow), " ")
	want := `{"regex":"x","tools":["Bash"]} "Read"`
	if got != want {
		t.Fatalf("allow = %s, want %s", got, want)
	}
	if d, reason := m.CheckArgs("Bash", map[string]any{"command": "ls a"}, ""); d == DecisionAllow && strings.Contains(reason, "Bash(ls *)") {
		t.Fatalf("ls still allowed by the removed rule: %s", reason)
	}
	if d, reason := m.CheckArgs("Bash", map[string]any{"command": "make a"}, ""); d == DecisionAllow {
		t.Fatalf("make still allowed: %s", reason)
	}
}

// A string rule and an object rule naming the same spec are different entries.
func TestRemovedIsDeepEqualOnly(t *testing.T) {
	dir := t.TempDir()
	base := loadPerm(t, dir, "base.json", `{"permissions":{"allow":["Bash(ls *)"]}}`)
	over := loadPerm(t, dir, "over.json", `{"permissions":{"allow_removed":[{"rule":"Bash(ls *)"}]}}`)
	m := Merge(base, over)
	if len(m.Permissions.Allow) != 1 || m.Permissions.Allow[0].Rule != "Bash(ls *)" {
		t.Fatalf("allow = %v", ruleStrings(m.Permissions.Allow))
	}
	// And the object form does remove the object rule.
	base2 := loadPerm(t, dir, "base2.json", `{"permissions":{"deny":[{"rule":"Read(.env)","reason":"r"}]}}`)
	over2 := loadPerm(t, dir, "over2.json", `{"permissions":{"deny_removed":[{"reason":"r","rule":"Read(.env)"}]}}`)
	if m2 := Merge(base2, over2); len(m2.Permissions.Deny) != 0 {
		t.Fatalf("deny = %v", ruleStrings(m2.Permissions.Deny))
	}
}

// A layer's own tombstone applies after its own additions.
func TestLayerTombstoneAppliesAfterItsAdditions(t *testing.T) {
	dir := t.TempDir()
	base := loadPerm(t, dir, "base.json", `{"permissions":{"ask":["Read"],"ask_removed":["Read"]}}`)
	over := loadPerm(t, dir, "over.json", `{"permissions":{"allow":["Read"],"allow_removed":["Read"]}}`)
	m := Merge(base, over)
	if len(m.Permissions.Allow) != 0 || len(m.Permissions.Ask) != 0 {
		t.Fatalf("allow=%v ask=%v", ruleStrings(m.Permissions.Allow), ruleStrings(m.Permissions.Ask))
	}
	// The merged (effective) config carries no tombstones.
	if len(m.Permissions.AllowRemoved)+len(m.Permissions.AskRemoved)+len(m.Permissions.DenyRemoved) != 0 {
		t.Fatalf("merged config kept tombstones")
	}
}

// An "Allow always" rewrite of the user file keeps its tombstones verbatim.
func TestPersistKeepsRemovedLists(t *testing.T) {
	dir := t.TempDir()
	u := writePerm(t, dir, "user.json", `{"permissions":{"allow":[],"deny_removed":["X",{"rule":"Y"}]}}`)
	if err := persistApproval(u, "Read", `{"file_path":"a.go"}`, ""); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(u)
	var doc struct {
		Permissions struct {
			Allow       []any `json:"allow"`
			DenyRemoved []any `json:"deny_removed"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Permissions.Allow) != 1 {
		t.Fatalf("allow not persisted:\n%s", data)
	}
	b, _ := json.Marshal(doc.Permissions.DenyRemoved)
	if string(b) != `["X",{"rule":"Y"}]` {
		t.Fatalf("deny_removed = %s\n%s", b, data)
	}
}

// A skill overlay's tombstones are ignored by the reloader.
func TestSkillOverlayTombstonesIgnored(t *testing.T) {
	dir := t.TempDir()
	base := writePerm(t, dir, "base.json", `{"permissions":{"allow":["Bash(make *)"]}}`)
	skill := loadPerm(t, dir, "skill.json", `{"permissions":{"allow":["Read"],"allow_removed":["Bash(make *)"]}}`)
	r := NewReloader(base, nil, []*Config{skill})
	got := ruleStrings(r.Snapshot().Permissions.Allow)
	if strings.Join(got, " ") != `"Bash(make *)" "Read"` {
		t.Fatalf("allow = %v", got)
	}
}

// RemovedBaseDenies names the shipped deny rules a higher layer's tombstone
// dropped (what the reloader logs on each load).
func TestRemovedBaseDenies(t *testing.T) {
	dir := t.TempDir()
	base := loadPerm(t, dir, "base.json", `{"permissions":{"deny":["Bash(rm -rf *)",{"regex":"mkfs","tools":["Bash"]},"Read(.env)"]}}`)
	over := loadPerm(t, dir, "over.json", `{"permissions":{"deny_removed":["Read(.env)",{"tools":["Bash"],"regex":"mkfs"}]}}`)
	got := RemovedBaseDenies(base, Merge(base, over))
	if strings.Join(got, " ") != `"/mkfs/" "Read(.env)"` {
		t.Fatalf("removed = %v", got)
	}
	if got := RemovedBaseDenies(base, Merge(base)); len(got) != 0 {
		t.Fatalf("nothing removed: %v", got)
	}
}
