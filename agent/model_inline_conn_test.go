package agent

import "testing"

// An empty inline provider/base_url/api_key on a model (what the Settings
// page sends to mask a lower layer's value once a provider_ref is picked)
// falls back to the provider's connection.
func TestEmptyInlineConnectionFallsBackToProvider(t *testing.T) {
	providers := map[string]RuntimeProviderConfig{
		"p": {Kind: "openai_compat", BaseURL: "http://provider", APIKey: "provider-key"},
	}
	models := map[string]ModelEntry{
		"m": {ProviderRef: "p", Model: "x", Provider: "", BaseURL: "", APIKey: ""},
	}
	out, err := normalizeModelCatalog(models, providers)
	if err != nil {
		t.Fatal(err)
	}
	got := out["m"]
	if got.Provider != "openai_compat" || got.BaseURL != "http://provider" || got.APIKey != "provider-key" {
		t.Fatalf("empty inline fields did not fall back to the provider: %+v", got)
	}
}
