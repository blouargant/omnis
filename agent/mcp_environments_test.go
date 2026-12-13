package agent

import (
	"context"
	"testing"

	"google.golang.org/adk/v2/tool"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// envFixture builds the connector iaparc with environments prod (default),
// lab and preprod; each environment's toolset lists one tool named after it.
func envFixture(t *testing.T, withDefault bool) (*environmentToolset, map[string]*fakeListing) {
	t.Helper()
	lists := map[string]*fakeListing{}
	var members []envMember
	for _, n := range []string{"iaparc", "iaparc-lab", "iaparc-preprod"} {
		l := &fakeListing{name: n, tokens: 10}
		l.tools = []tool.Tool{echoTool(t, "tool_"+n, n)}
		lists[n] = l
		members = append(members, envMember{
			Server:  n,
			Label:   n,
			Default: withDefault && n == "iaparc",
			Handle:  &mcpcfg.Handle{Name: n, Toolset: l},
			listing: l,
		})
	}
	return &environmentToolset{connector: "iaparc", members: members}, lists
}

func withBindings(t *testing.T, b map[string]map[string]string) {
	t.Helper()
	SetMCPBindingResolver(func(sid string) map[string]string { return b[sid] })
	t.Cleanup(func() { SetMCPBindingResolver(nil) })
}

func envToolNames(t *testing.T, ts tool.Toolset, ctx fakeToolCtx) []string {
	t.Helper()
	list, err := ts.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tl := range list {
		out = append(out, tl.Name())
	}
	return out
}

func TestEnvironmentToolsetListsBoundEnvironment(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-lab"}})
	got := envToolNames(t, ets, fakeToolCtx{sid: "s1"})
	if len(got) != 1 || got[0] != "tool_iaparc-lab" {
		t.Fatalf("got %v", got)
	}
	if srv, _, ok := ets.Resolved("s1"); !ok || srv != "iaparc-lab" {
		t.Fatalf("Resolved = %q %v", srv, ok)
	}
}

func TestEnvironmentToolsetFallsBackToDefault(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, nil)
	got := envToolNames(t, ets, fakeToolCtx{sid: "s1"})
	if len(got) != 1 || got[0] != "tool_iaparc" {
		t.Fatalf("got %v", got)
	}
}

func TestEnvironmentToolsetNoneWithoutDefault(t *testing.T) {
	ets, _ := envFixture(t, false)
	withBindings(t, nil)
	if got := envToolNames(t, ets, fakeToolCtx{sid: "s1"}); got != nil {
		t.Fatalf("got %v", got)
	}
	if _, _, ok := ets.Resolved("s1"); ok {
		t.Fatal("want none")
	}
}

func TestBindingNoneMeansNoTools(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "none"}})
	if got := envToolNames(t, ets, fakeToolCtx{sid: "s1"}); got != nil {
		t.Fatalf("got %v", got)
	}
}

func TestBindingToMissingEnvironmentIsNone(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-gone"}})
	if got := envToolNames(t, ets, fakeToolCtx{sid: "s1"}); got != nil {
		t.Fatalf("a binding to a missing environment must give none, got %v", got)
	}
	// Another connector's server is not an environment of this one either.
	withBindings(t, map[string]map[string]string{"s2": {"iaparc": "github"}})
	if _, _, ok := ets.Resolved("s2"); ok {
		t.Fatal("want none")
	}
}

func TestEnvironmentToolsetUsesRootSessionInSubAgent(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-preprod"}})
	got := envToolNames(t, ets, fakeToolCtx{sid: "ephemeral-sub", root: "s1"})
	if len(got) != 1 || got[0] != "tool_iaparc-preprod" {
		t.Fatalf("got %v", got)
	}
}

func TestEstimatedTokensNeverLists(t *testing.T) {
	ets, lists := envFixture(t, true)
	if ets.Listed() {
		t.Fatal("nothing listed yet")
	}
	// A cached listing of lab (as left by an earlier session), read only.
	lists["iaparc-lab"].set(func(f *fakeListing) { f.tokens, f.listed = 99, true })
	if !ets.Listed() {
		t.Fatal("lab is cached")
	}
	if n := ets.EstimatedTokens(); n != 99 {
		t.Fatalf("EstimatedTokens = %d", n)
	}
	for n, l := range lists {
		if c := l.calls.Load(); c != 0 {
			t.Fatalf("%s listed %d times", n, c)
		}
	}
}

func connectorConfig(readOnly bool) *mcpcfg.Config {
	http := func(name string, env *mcpcfg.Environment) mcpcfg.Server {
		return mcpcfg.Server{Name: name, Type: "http", URL: "https://x/" + name, ReadOnly: readOnly, Environment: env}
	}
	c := &mcpcfg.Config{Servers: map[string]mcpcfg.Server{
		"iaparc":     http("iaparc", &mcpcfg.Environment{Label: "prod", Default: true}),
		"iaparc-lab": http("iaparc-lab", &mcpcfg.Environment{Of: "iaparc", Label: "lab"}),
		"github":     http("github", nil),
	}}
	mcpcfg.NormalizeEnvironments(c)
	return c
}

func connectorHandles(c *mcpcfg.Config) []*mcpcfg.Handle {
	var hs []*mcpcfg.Handle
	for _, s := range c.ServerList() {
		ct := &mcpcfg.CachedToolset{}
		hs = append(hs, &mcpcfg.Handle{Name: s.Name, Toolset: ct, Cached: ct, ReadOnly: s.ReadOnly, Environment: s.Environment})
	}
	return hs
}

func TestAgentMountingConnectorGetsOneToolset(t *testing.T) {
	c := connectorConfig(false)
	hs := connectorHandles(c)
	mounts := mountConnectors("a", hs, []string{"iaparc", "github"}, false)
	if len(mounts) != 2 {
		t.Fatalf("mounts = %+v", mounts)
	}
	byName := map[string]mcpMount{}
	for _, m := range mounts {
		byName[m.Name] = m
	}
	ets, ok := byName["iaparc"].Toolset.(*environmentToolset)
	if !ok || ets.Name() != "iaparc" || len(ets.members) != 2 {
		t.Fatalf("iaparc mount = %#v", byName["iaparc"])
	}
	var gh *mcpcfg.Handle
	for _, h := range hs {
		if h.Name == "github" {
			gh = h
		}
	}
	if byName["github"].Toolset != gh.Toolset {
		t.Fatal("a plain server mounts its own toolset")
	}
	got := mcpMountToolsets(mounts, 0)
	if len(got) != 2 {
		t.Fatalf("toolsets = %v", got)
	}
	names := map[string]bool{}
	for _, ts := range got {
		names[ts.Name()] = true
	}
	if !names["iaparc"] {
		t.Fatalf("no toolset named iaparc: %v", names)
	}
	// Naming an environment directly mounts that environment alone.
	direct := mountConnectors("a", hs, []string{"iaparc-lab"}, false)
	if len(direct) != 1 || direct[0].Name != "iaparc-lab" {
		t.Fatalf("direct = %+v", direct)
	}
	if _, isEnv := direct[0].Toolset.(*environmentToolset); isEnv {
		t.Fatal("an environment named directly is a plain mount")
	}
	// Handles carrying no environment: identical to the old handle mount.
	var bare []*mcpcfg.Handle
	for _, h := range hs {
		b := *h
		b.Environment = nil
		bare = append(bare, &b)
	}
	plain := mountConnectors("a", bare, []string{"iaparc"}, false)
	if len(plain) != 1 || plain[0].Name != "iaparc" {
		t.Fatalf("plain = %+v", plain)
	}
	if _, isEnv := plain[0].Toolset.(*environmentToolset); isEnv {
		t.Fatal("without environments there is no connector")
	}
}

func TestReadOnlyAgentAndNonReadOnlyConnector(t *testing.T) {
	c := connectorConfig(false)
	if got := mountConnectors("a", connectorHandles(c), []string{"iaparc"}, true); len(got) != 0 {
		t.Fatalf("read-only agent must not mount a non read-only connector: %+v", got)
	}
	ro := connectorConfig(true)
	got := mountConnectors("a", connectorHandles(ro), []string{"iaparc"}, true)
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	if ets, ok := got[0].Toolset.(*environmentToolset); !ok || len(ets.members) != 2 {
		t.Fatalf("got %#v", got[0])
	}
}

func TestDeferredConnectorListsResolvedEnvironmentOnly(t *testing.T) {
	ets, lists := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-lab"}})
	mounts := []mcpMount{{Name: "iaparc", Listing: ets, Toolset: ets}}
	got := mcpMountToolsets(mounts, 1) // budget below the listing: deferred
	if len(got) != 1 || got[0].Name() != "iaparc" {
		t.Fatalf("got %v", got)
	}
	names := envToolNames(t, got[0], fakeToolCtx{sid: "s1"})
	if len(names) != 1 || names[0] != "tool_iaparc-lab" {
		t.Fatalf("names = %v", names)
	}
	if d, ok := got[0].(*deferredMCPToolset); !ok || !d.deferred() {
		t.Fatal("want the connector deferred")
	}
	if lists["iaparc"].calls.Load() != 0 || lists["iaparc-preprod"].calls.Load() != 0 {
		t.Fatal("an environment the session did not resolve was listed")
	}
}

// Handles alone (no config file) carry the connector: the parent and its
// environment mount as one toolset, and a "none" binding gives no tools.
func TestHandlesCarryConnectorWithoutConfig(t *testing.T) {
	prod := &fakeListing{name: "iaparc", tools: []tool.Tool{echoTool(t, "tool_prod", "prod")}}
	lab := &fakeListing{name: "iaparc-lab", tools: []tool.Tool{echoTool(t, "tool_lab", "lab")}}
	hs := []*mcpcfg.Handle{
		{Name: "iaparc", Toolset: prod, Environment: &mcpcfg.Environment{Label: "prod", Default: true}},
		{Name: "iaparc-lab", Toolset: lab, Environment: &mcpcfg.Environment{Of: "iaparc", Label: "lab"}},
	}
	mounts := mountConnectors("a", hs, []string{"iaparc"}, false)
	if len(mounts) != 1 {
		t.Fatalf("mounts = %+v", mounts)
	}
	ets, ok := mounts[0].Toolset.(*environmentToolset)
	if !ok || ets.Name() != "iaparc" || len(ets.members) != 2 {
		t.Fatalf("mount = %#v", mounts[0])
	}
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "none"}, "s2": {"iaparc": "iaparc-lab"}})
	if got := envToolNames(t, ets, fakeToolCtx{sid: "s1"}); got != nil {
		t.Fatalf("none: got %v", got)
	}
	if got := envToolNames(t, ets, fakeToolCtx{sid: "s2"}); len(got) != 1 || got[0] != "tool_lab" {
		t.Fatalf("lab: got %v", got)
	}
	if got := envToolNames(t, ets, fakeToolCtx{sid: "s3"}); len(got) != 1 || got[0] != "tool_prod" {
		t.Fatalf("default: got %v", got)
	}
}

// steerCtx plants a steering session tag, as a surface does before Run.
type steerCtx struct {
	fakeToolCtx
	steer string
}

func (s steerCtx) Value(key any) any {
	return WithSteerSession(context.Background(), s.steer).Value(key)
}

func TestEnvSessionIDPrefersSteerSession(t *testing.T) {
	ctx := steerCtx{fakeToolCtx: fakeToolCtx{sid: "ephemeral"}, steer: "s1"}
	if got := envSessionID(ctx); got != "s1" {
		t.Fatalf("envSessionID = %q", got)
	}
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-preprod"}})
	list, err := ets.Tools(ctx)
	if err != nil || len(list) != 1 || list[0].Name() != "tool_iaparc-preprod" {
		t.Fatalf("Tools = %v, %v", list, err)
	}
}

func TestBadBindingLogIsBounded(t *testing.T) {
	for i := 0; i < badBindingLogMax+10; i++ {
		logBadBindingOnce(string(rune('a'+i%26))+string(rune(i)), "c")
	}
	badBindingMu.Lock()
	n := len(badBindingLogged)
	badBindingMu.Unlock()
	if n > badBindingLogMax {
		t.Fatalf("%d entries", n)
	}
	if !logBadBindingOnce("fresh", "c") || logBadBindingOnce("fresh", "c") {
		t.Fatal("a pair is logged once")
	}
}

// Naming a connector and one of its environments mounts the connector only:
// the environment's tools would otherwise be declared twice.
func TestConnectorAndItsEnvironmentNamedMountsConnectorOnly(t *testing.T) {
	hs := connectorHandles(connectorConfig(false))
	mounts := mountConnectors("a", hs, []string{"iaparc", "iaparc-lab", "github"}, false)
	names := map[string]bool{}
	for _, m := range mounts {
		names[m.Name] = true
	}
	if len(mounts) != 2 || !names["iaparc"] || !names["github"] || names["iaparc-lab"] {
		t.Fatalf("mounts = %+v", mounts)
	}
	if _, ok := mounts[0].Toolset.(*environmentToolset); !ok && mounts[0].Name == "iaparc" {
		t.Fatal("iaparc must be the connector toolset")
	}
}

func TestEventsServerNamesDeduped(t *testing.T) {
	e := &eventsTools{servers: []string{"iaparc", "github", "GitHub"}, envs: []*environmentToolset{{connector: "iaparc"}}}
	got := e.serverNames()
	if len(got) != 2 {
		t.Fatalf("serverNames = %v", got)
	}
}
