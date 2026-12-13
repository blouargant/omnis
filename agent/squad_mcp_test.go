package agent

import (
	"reflect"
	"testing"
)

func TestSquadMCPServersUnionsMembersAndNestedSubAgents(t *testing.T) {
	rs := RuntimeSettings{
		Agents: []RuntimeAgentConfig{
			{Name: "lead", MCPServers: []string{"github"}},
			{Name: "coder", MCPServers: []string{"fs", "github"}},
			{Name: "critic", SubAgents: []string{"fetcher"}},
			{Name: "fetcher", MCPServers: []string{"browser"}},
			{Name: "other", MCPServers: []string{"jira"}},
		},
		Squads: []RuntimeSquadConfig{
			{Name: "dev", Leader: "lead", Members: []string{"coder", "critic"}},
			{Name: "omnis", Members: []string{"omnis"}},
		},
	}
	if got := squadMCPServers(rs, "dev"); !reflect.DeepEqual(got, []string{"browser", "fs", "github"}) {
		t.Fatalf("dev servers = %v", got)
	}
	if got := squadMCPServers(rs, "omnis"); len(got) != 0 {
		t.Fatalf("router squad servers = %v, want none", got)
	}
	if got := squadMCPServers(rs, "nope"); len(got) != 0 {
		t.Fatalf("unknown squad servers = %v", got)
	}
}

func TestSquadRootAcceptsCollection(t *testing.T) {
	rs := RuntimeSettings{
		Agents: []RuntimeAgentConfig{
			{Name: "lead", CollectionConnectors: true},
			{Name: "solo", CollectionConnectors: false},
		},
		Squads: []RuntimeSquadConfig{
			{Name: "Dev", Leader: "lead", Members: []string{"solo"}},
			{Name: "Solo", Members: []string{"solo"}},
		},
	}
	if !squadRootAcceptsCollection(rs, "dev") {
		t.Fatal("accepting leader reported as opted out")
	}
	if squadRootAcceptsCollection(rs, "solo") {
		t.Fatal("leaderless root with collection_connectors:false reported as accepting")
	}
	if !squadRootAcceptsCollection(rs, "unknown") {
		t.Fatal("unknown squad must keep the default (accepting)")
	}
}
