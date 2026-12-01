package agent

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blouargant/omnis/internal/claudeplugins"
)

// pluginMCPSentence is the translation-note sentence a plugin's agents get when
// plugin_mcp_servers mounts MCP servers on them.
const pluginMCPSentence = "When MCP tools for this service are available, prefer them to running its command line in a shell."

// writeAiforgeMCP declares the `aiforge` HTTP server in the system layer.
func writeAiforgeMCP(t *testing.T, sys string) {
	t.Helper()
	writeFile(t, filepath.Join(sys, "mcp_config.json"),
		`{"servers": {"aiforge": {"type": "http", "url": "http://127.0.0.1:1/mcp"}}}`)
}

func demoAgents(t *testing.T, s RuntimeSettings) []RuntimeAgentConfig {
	t.Helper()
	var out []RuntimeAgentConfig
	for _, a := range s.Agents {
		if a.Plugin == "demo" {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		t.Fatal("the demo plugin resolved no agent")
	}
	return out
}

func TestPluginMCPServersAppended(t *testing.T) {
	sys, _ := pluginResolveEnv(t, `{"agents": ["leader"], "router_squad": "none",
		"plugin_mcp_servers": {"demo": ["aiforge"]}}`, "")
	writeAiforgeMCP(t, sys)
	s, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range demoAgents(t, s) {
		if !reflect.DeepEqual(a.MCPServers, []string{"aiforge"}) {
			t.Errorf("%s mcp_servers = %v, want [aiforge]", a.Name, a.MCPServers)
		}
		// The server's tools and skills need the mcp group (and Skill, which
		// every plugin agent has).
		if !slices.Contains(a.Tools, "mcp") || !slices.Contains(a.Tools, "Skill") {
			t.Errorf("%s tools = %v, want mcp and Skill", a.Name, a.Tools)
		}
	}
	if l, ok := resolvedAgent(t, s, "leader"); !ok || len(l.MCPServers) != 0 {
		t.Errorf("an omnis agent must not get the plugin's servers: %+v", l.MCPServers)
	}
	infos := ClaudePlugins()
	if len(infos) != 1 || !reflect.DeepEqual(infos[0].MCPServers, []string{"aiforge"}) {
		t.Errorf("ClaudePlugins() = %+v, want demo reporting [aiforge]", infos)
	}

	// A mapping for another plugin leaves this one untouched.
	other := claudeplugins.Plugin{Name: "other", Agents: []claudeplugins.Agent{{Name: "solo", Body: "x"}}}
	agents, _ := convertPlugin(other, nil, nil, nil)
	if len(agents) != 1 || len(agents[0].Entry.MCPServers) != 0 || slices.Contains(agents[0].Entry.Tools, "mcp") {
		t.Errorf("a plugin with no mapping must mount nothing: %+v", agents)
	}
}

func TestPluginMCPServersUnknownDropped(t *testing.T) {
	sys, _ := pluginResolveEnv(t, `{"agents": ["leader"], "router_squad": "none",
		"plugin_mcp_servers": {"demo": ["ghost", "AIFORGE", "aiforge"]}}`, "")
	logs := captureLog(t)
	writeAiforgeMCP(t, sys)
	s, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatalf("an unknown server must never fail the config: %v", err)
	}
	for _, a := range demoAgents(t, s) {
		if !reflect.DeepEqual(a.MCPServers, []string{"aiforge"}) {
			t.Errorf("%s mcp_servers = %v, want [aiforge] (unknown dropped, duplicate folded)", a.Name, a.MCPServers)
		}
	}
	if !strings.Contains(logs.String(), `"ghost"`) {
		t.Errorf("the dropped server must be logged, got:\n%s", logs.String())
	}

	// Only unknown servers: nothing is mounted at all.
	writeFile(t, filepath.Join(sys, "agents.json"), `{"agents": ["leader"], "router_squad": "none",
		"plugin_mcp_servers": {"demo": ["ghost"]}}`)
	s, err = ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range demoAgents(t, s) {
		if len(a.MCPServers) != 0 || slices.Contains(a.Tools, "mcp") || strings.Contains(a.Instruction, pluginMCPSentence) {
			t.Errorf("%s: no known server must mean no mount: servers %v tools %v", a.Name, a.MCPServers, a.Tools)
		}
	}
}

func TestPluginMCPServersAbsentByteIdentical(t *testing.T) {
	p := discoverDemoPlugin(t) // before pluginResolveEnv moves the working directory
	sys, _ := pluginResolveEnv(t, "", "")
	writeAiforgeMCP(t, sys)
	without, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sys, "agents.json"), `{"agents": ["leader"], "router_squad": "none", "plugin_mcp_servers": {}}`)
	empty, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatal(err)
	}
	a, b := demoAgents(t, without), demoAgents(t, empty)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("an empty map must resolve exactly like no key:\n%+v\n%+v", a, b)
	}
	for _, x := range a {
		if len(x.MCPServers) != 0 || slices.Contains(x.Tools, "mcp") {
			t.Errorf("%s mounts MCP with no mapping: %v %v", x.Name, x.MCPServers, x.Tools)
		}
	}
	nilAgents, nilSquad := convertPlugin(p, defaultClaudeModelMap, testClaudeCatalog(), nil)
	emptyAgents, emptySquad := convertPlugin(p, defaultClaudeModelMap, testClaudeCatalog(), []string{})
	if !reflect.DeepEqual(nilAgents, emptyAgents) || !reflect.DeepEqual(nilSquad, emptySquad) {
		t.Error("convertPlugin with no servers must not depend on nil vs empty")
	}
}

func TestPluginNoteMentionsMCPTools(t *testing.T) {
	p := claudeplugins.Plugin{Name: "demo", Agents: []claudeplugins.Agent{{Name: "solo", Body: "x"}}}
	if got := pluginTranslationNote(p, false); strings.Contains(got, pluginMCPSentence) {
		t.Errorf("no mapped server: the note must not mention MCP tools:\n%s", got)
	}
	if got := pluginTranslationNote(p, true); !strings.Contains(got, pluginMCPSentence) {
		t.Errorf("mapped servers: the note must say %q:\n%s", pluginMCPSentence, got)
	}
	agents, _ := convertPlugin(p, nil, nil, []string{"aiforge"})
	if !strings.Contains(agents[0].Entry.Instruction, pluginMCPSentence) {
		t.Errorf("a mapped plugin agent's instruction must carry the sentence:\n%s", agents[0].Entry.Instruction)
	}
	agents, _ = convertPlugin(p, nil, nil, nil)
	if strings.Contains(agents[0].Entry.Instruction, pluginMCPSentence) {
		t.Error("an unmapped plugin agent's instruction must not carry the sentence")
	}
}

// A plugin_mcp_servers key naming no discovered plugin (a typo) is logged,
// never a failed config.
func TestPluginMCPServersUnknownPluginLogged(t *testing.T) {
	sys, _ := pluginResolveEnv(t, `{"agents": ["leader"], "router_squad": "none",
		"plugin_mcp_servers": {"dmeo": ["aiforge"], "demo": ["aiforge"]}}`, "")
	logs := captureLog(t)
	writeAiforgeMCP(t, sys)
	if _, err := ResolveRuntimeSettings(Options{}); err != nil {
		t.Fatalf("an unknown plugin must never fail the config: %v", err)
	}
	if !strings.Contains(logs.String(), `plugin_mcp_servers names plugin "dmeo"`) {
		t.Errorf("the unknown plugin must be logged, got:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), `names plugin "demo"`) {
		t.Errorf("a discovered plugin must not be logged:\n%s", logs.String())
	}
}
