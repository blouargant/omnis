package main

import (
	"strings"
	"testing"
)

// A save of models.json through the parsed editor must keep a model's
// `prompt_profile`: dropping it would silently switch its scaffold texts.
func TestModelsConfigRoundTripKeepsPromptProfile(t *testing.T) {
	body := `{"providers":{"gw":{"kind":"openai_compat","base_url":"https://x/v1","api_key":"K"}},"models":{"a":{"provider_ref":"gw","model":"m","prompt_profile":"light"},"b":{"provider_ref":"gw","model":"n"}}}`
	got := roundTripParsedConfig(t, "models", body)
	if !strings.Contains(got, `"prompt_profile":"light"`) {
		t.Fatalf("prompt_profile did not survive the round trip:\n%s", got)
	}
	if strings.Count(got, `"prompt_profile"`) != 1 {
		t.Fatalf("prompt_profile added to a model that had none:\n%s", got)
	}
}

// stop_judge_model_ref is a top-level models.json key the editor must keep.
func TestModelsConfigRoundTripKeepsStopJudgeModelRef(t *testing.T) {
	body := `{"providers":{"gw":{"kind":"openai_compat","base_url":"https://x/v1","api_key":"K"}},"models":{"a":{"provider_ref":"gw","model":"m"}},"stop_judge_model_ref":"a"}`
	got := roundTripParsedConfig(t, "models", body)
	if !strings.Contains(got, `"stop_judge_model_ref":"a"`) {
		t.Fatalf("stop_judge_model_ref did not survive the round trip:\n%s", got)
	}
}
