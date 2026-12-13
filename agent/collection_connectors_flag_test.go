package agent

import "testing"

func TestCollectionConnectorsEnabled(t *testing.T) {
	f, tr := false, true
	if !collectionConnectorsEnabled(nil) || !collectionConnectorsEnabled(&tr) {
		t.Fatal("absent or true must enable")
	}
	if collectionConnectorsEnabled(&f) {
		t.Fatal("explicit false must disable")
	}
	if normalizedAgentConfig(RuntimeAgentConfig{CollectionConnectors: false}).CollectionConnectors {
		t.Fatal("false lost in resolution")
	}
}

func TestResolveAgentEntriesCollectionConnectors(t *testing.T) {
	f := false
	out, err := resolveAgentEntries([]AgentEntry{{Name: "a"}, {Name: "b", CollectionConnectors: &f}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !out[0].CollectionConnectors || out[1].CollectionConnectors {
		t.Fatalf("got %v %v", out[0].CollectionConnectors, out[1].CollectionConnectors)
	}
}

func TestDefaultAgentsCollectionConnectors(t *testing.T) {
	for _, a := range defaultAgents() {
		if !a.CollectionConnectors {
			t.Fatalf("%s opts out", a.Name)
		}
	}
}
