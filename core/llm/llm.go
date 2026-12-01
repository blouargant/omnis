// Package llm picks an LLM provider based on environment and exposes a
// common ADK model.LLM. Supported providers:
//
//   - gemini         (uses google.golang.org/adk/model/gemini)
//   - anthropic      (Anthropic Messages API)
//   - openai         (OpenAI Chat Completions API)
//   - openai_compat  (any OpenAI-compatible endpoint, e.g. Ollama, vLLM,
//     Together, Groq, Mistral; requires OPENAI_BASE_URL)
//
// Selection env:
//
//	OMNIS_PROVIDER  → one of the names above (default: openai_compat)
//	OMNIS_MODEL     → provider-specific model id (defaults below)
//
// Auth env (per provider):
//
//	gemini:        GOOGLE_API_KEY or GEMINI_API_KEY
//	anthropic:     ANTHROPIC_API_KEY
//	openai:        OPENAI_API_KEY
//	openai_compat: OPENAI_API_KEY (optional) + OPENAI_BASE_URL (required)
package llm

import (
	"context"
	"fmt"
	"os"
	"strings"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/gemini"
)

// Default model id per provider.
var defaultModel = map[string]string{
	"gemini":        "gemini-2.5-flash",
	"anthropic":     "claude-sonnet-4-5",
	"openai":        "gpt-4o-mini",
	"openai_compat": "gpt-4o-mini",
}

// Selection captures explicit model/provider connection settings.
type Selection struct {
	Provider string
	Model    string
	BaseURL  string
	APIKey   string
	// DisableStreaming forces the adapter to use the non-streaming endpoint
	// even when the runner requests SSE streaming. Set per-model via
	// models.json `disable_streaming` for backends whose streamed output
	// misbehaves. No effect on the gemini provider.
	DisableStreaming bool
	// PromptCache enables Anthropic-style prompt caching on the OpenAI-compat
	// adapter: it adds `cache_control: {"type": "ephemeral"}` breakpoints to the
	// long-lived request prefix so an upstream LiteLLM proxy caches it against
	// the backing Anthropic model. Set per-model via models.json `prompt_cache`.
	// Only the openai/openai_compat adapters honour it (LiteLLM is reached via
	// openai_compat); no effect on gemini or the native anthropic adapter.
	PromptCache bool
	// MaxOutputTokens is sent as the request's `max_tokens` when the request
	// itself sets none (models.json `max_output_tokens`). Zero leaves the
	// adapter's own behaviour: no field on openai/openai_compat, the built-in
	// default on anthropic. No effect on gemini.
	MaxOutputTokens int
	// Vision marks a model that accepts images: images a tool returned
	// (toolmedia refs in a function response) are sent to it by the openai
	// and anthropic adapters (models.json `vision`). False sends the text
	// lines only. No effect on gemini.
	Vision bool
}

// New returns an ADK LLM selected by OMNIS_PROVIDER.
func New(ctx context.Context) (model.LLM, error) {
	return NewWithSelection(ctx, Selection{
		Provider: os.Getenv("OMNIS_PROVIDER"),
		Model:    os.Getenv("OMNIS_MODEL"),
		BaseURL:  os.Getenv("OMNIS_BASE_URL"),
		APIKey:   os.Getenv("OMNIS_API_KEY"),
	})
}

// NewWith returns an ADK LLM using an explicit provider/model selection.
// Empty values fall back to the package defaults, matching New().
func NewWith(ctx context.Context, provider, modelName string) (model.LLM, error) {
	return NewWithSelection(ctx, Selection{Provider: provider, Model: modelName})
}

// NewWithSelection returns an ADK LLM using explicit provider/model/baseURL/
// apiKey settings. Empty values fall back to provider-specific environment
// variables and defaults.
func NewWithSelection(ctx context.Context, sel Selection) (model.LLM, error) {
	provider, modelName, err := resolveProviderModel(sel.Provider, sel.Model)
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimSpace(sel.BaseURL)
	apiKey := strings.TrimSpace(sel.APIKey)

	if apiKey == "" {
		switch provider {
		case "gemini":
			apiKey = firstEnv("GOOGLE_API_KEY", "GEMINI_API_KEY")
		case "anthropic":
			apiKey = os.Getenv("ANTHROPIC_API_KEY")
		case "openai", "openai_compat":
			apiKey = os.Getenv("OPENAI_API_KEY")
		}
	}
	if baseURL == "" {
		switch provider {
		case "openai", "openai_compat":
			baseURL = os.Getenv("OPENAI_BASE_URL")
		case "anthropic":
			baseURL = os.Getenv("ANTHROPIC_BASE_URL")
		}
	}

	switch provider {
	case "gemini":
		if apiKey == "" {
			return nil, fmt.Errorf("llm: gemini requires GOOGLE_API_KEY or GEMINI_API_KEY")
		}
		m, err := gemini.NewModel(ctx, modelName, &genai.ClientConfig{APIKey: apiKey})
		if err != nil {
			return nil, err
		}
		return stripHostKeys(m), nil

	case "anthropic":
		if apiKey == "" {
			return nil, fmt.Errorf("llm: anthropic requires ANTHROPIC_API_KEY")
		}
		return applyModelPrefs(NewAnthropic(modelName, apiKey, baseURL), sel), nil

	case "openai":
		if apiKey == "" {
			return nil, fmt.Errorf("llm: openai requires OPENAI_API_KEY")
		}
		return applyModelPrefs(NewOpenAI(modelName, apiKey, baseURL), sel), nil

	case "openai_compat":
		if baseURL == "" {
			return nil, fmt.Errorf("llm: openai_compat requires OPENAI_BASE_URL")
		}
		return applyModelPrefs(NewOpenAI(modelName, apiKey, baseURL), sel), nil

	default:
		return nil, fmt.Errorf("llm: unknown provider %q (want gemini|anthropic|openai|openai_compat)", provider)
	}
}

// applyModelPrefs flips the per-model adapter flags carried on the Selection:
// the non-streaming preference (both adapters) and prompt caching (openAI
// only — LiteLLM is reached via the openai_compat path that builds an *openAI).
// Unknown adapter types (e.g. gemini) pass through unchanged.
func applyModelPrefs(m model.LLM, sel Selection) model.LLM {
	switch v := m.(type) {
	case *openAI:
		v.forceNonStreaming = sel.DisableStreaming
		v.promptCache = sel.PromptCache
		v.maxOutputTokens = int32(sel.MaxOutputTokens)
		v.vision = sel.Vision
	case *anthropic:
		v.forceNonStreaming = sel.DisableStreaming
		v.maxOutputTokens = int32(sel.MaxOutputTokens)
		v.vision = sel.Vision
	}
	return m
}

func resolveProviderModel(provider, modelName string) (string, string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		provider = "openai_compat"
	}
	if _, ok := defaultModel[provider]; !ok {
		return "", "", fmt.Errorf("llm: unknown provider %q (want gemini|anthropic|openai|openai_compat)", provider)
	}

	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		modelName = defaultModel[provider]
	}
	if modelName == "" {
		return "", "", fmt.Errorf("llm: OMNIS_MODEL must be set for provider %q", provider)
	}
	return provider, modelName, nil
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
