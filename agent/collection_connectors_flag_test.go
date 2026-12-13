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
