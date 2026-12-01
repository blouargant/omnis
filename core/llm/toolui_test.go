package llm

import (
	"context"
	"iter"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/toolmedia"
)

func uiResponse(withOutput bool) *genai.FunctionResponse {
	resp := map[string]any{toolmedia.UIKey: map[string]any{"server": "s", "resource_uri": "ui://s/v", "tool": "t", "call_id": "c"}}
	if withOutput {
		resp["output"] = "visible text"
	} else {
		resp["other"] = "kept"
	}
	return &genai.FunctionResponse{ID: "c", Name: "t", Response: resp}
}

func TestUIKeyNotRenderedForTheModel(t *testing.T) {
	if got := renderFunctionResponse(uiResponse(true)); got != "visible text" {
		t.Fatalf("with output: %q", got)
	}
	got := renderFunctionResponse(uiResponse(false))
	if strings.Contains(got, "resource_uri") || strings.Contains(got, `"ui"`) || !strings.Contains(got, "kept") {
		t.Fatalf("without output: %q", got)
	}
}

// captureLLM records the request it receives.
type captureLLM struct{ req *model.LLMRequest }

func (c *captureLLM) Name() string { return "capture" }
func (c *captureLLM) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	c.req = req
	return func(func(*model.LLMResponse, error) bool) {}
}

func TestStripHostKeysForPassThroughAdapters(t *testing.T) {
	fr := uiResponse(true)
	req := &model.LLMRequest{Contents: []*genai.Content{
		{Role: "user", Parts: []*genai.Part{{Text: "hi"}}},
		{Role: "user", Parts: []*genai.Part{{FunctionResponse: fr}}},
	}}
	inner := &captureLLM{}
	for range stripHostKeys(inner).GenerateContent(context.Background(), req, false) {
	}
	sent := inner.req.Contents[1].Parts[0].FunctionResponse.Response
	if _, ok := sent[toolmedia.UIKey]; ok {
		t.Fatal("ui key sent to the model")
	}
	if sent["output"] != "visible text" {
		t.Fatalf("output lost: %#v", sent)
	}
	if _, ok := fr.Response[toolmedia.UIKey]; !ok {
		t.Fatal("the caller's request was modified")
	}
	if inner.req.Contents[0] != req.Contents[0] {
		t.Fatal("a content without a ui key was copied")
	}
}
