package llm

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"

	"github.com/blouargant/omnis/core/toolmedia"
)

// toolResponse is a function response as an MCP tool returns it: the text
// under "output" and the media refs under "media".
func toolResponse(id, name, output string, refs ...toolmedia.MediaRef) *genai.Part {
	resp := map[string]any{"output": output}
	if len(refs) > 0 {
		resp[toolmedia.Key] = refs
	}
	return &genai.Part{FunctionResponse: &genai.FunctionResponse{ID: id, Name: name, Response: resp}}
}

func imageRef(path string, index int) toolmedia.MediaRef {
	return toolmedia.MediaRef{Kind: "image", MIME: "image/png", File: filepath.Base(path), Path: path, Index: index}
}

func TestPlanToolImagesBudget(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "img-0.png")
	raw := writePNG(t, first, 1000, 1000, true)
	size := base64.StdEncoding.EncodedLen(len(raw))
	n := toolImageHistoryMax/size + 2 // over the 25 MiB budget
	var contents []*genai.Content
	for i := 0; i < n; i++ {
		p := filepath.Join(dir, "img-"+string(rune('a'+i))+".png")
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		contents = append(contents, &genai.Content{Role: "user", Parts: []*genai.Part{
			toolResponse("c"+string(rune('a'+i)), "shot", "[image 1]", imageRef(p, 1)),
		}})
	}

	plan := planToolImages(contents)
	kept, removed := 0, 0
	seenKept := false
	for _, c := range contents {
		ims := plan[c.Parts[0].FunctionResponse]
		if len(ims) != 1 {
			t.Fatalf("want 1 planned image per response, got %d", len(ims))
		}
		if ims[0].Removed {
			if seenKept {
				t.Fatal("a newer image was removed while an older one was kept")
			}
			if ims[0].Data != nil {
				t.Fatal("removed image still carries data")
			}
			removed++
		} else {
			seenKept = true
			kept += base64.StdEncoding.EncodedLen(len(ims[0].Data))
		}
	}
	if removed == 0 || kept > toolImageHistoryTarget || kept+size <= toolImageHistoryTarget {
		t.Fatalf("removed %d, kept %d bytes: want the fewest removals bringing the total under %d", removed, kept, toolImageHistoryTarget)
	}

	again := planToolImages(contents)
	if !reflect.DeepEqual(plan, again) {
		t.Fatal("the plan differs between two calls on the same history")
	}

	// Under the budget nothing is removed.
	small := planToolImages(contents[:2])
	for _, ims := range small {
		if ims[0].Removed {
			t.Fatal("image removed under the budget")
		}
	}
}

// runOfTwoTools is: user question, assistant with two calls, the two tool
// responses (each with one image), then a new user message.
func runOfTwoTools(t *testing.T) []*genai.Content {
	t.Helper()
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.png"), filepath.Join(dir, "b.png")
	writePNG(t, a, 40, 30, false)
	writePNG(t, b, 20, 10, false)
	return []*genai.Content{
		{Role: "user", Parts: []*genai.Part{{Text: "take two shots"}}},
		{Role: "model", Parts: []*genai.Part{
			{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "shot", Args: map[string]any{}}},
			{FunctionCall: &genai.FunctionCall{ID: "call_2", Name: "snap", Args: map[string]any{}}},
		}},
		{Role: "user", Parts: []*genai.Part{
			toolResponse("call_1", "shot", "[image 1: image/png, saved to "+a+"]", imageRef(a, 1)),
			toolResponse("call_2", "snap", "[image 2: image/png, saved to "+b+"]", imageRef(b, 2)),
		}},
		{Role: "user", Parts: []*genai.Part{{Text: "what do you see?"}}},
	}
}

func TestOpenAIToolImagesOneMessageAfterRun(t *testing.T) {
	o := &openAI{model: "m", vision: true}
	msgs := o.toMessages(&model.LLMRequest{Contents: runOfTwoTools(t)})
	var roles []string
	for _, m := range msgs {
		roles = append(roles, m.Role)
	}
	if got := strings.Join(roles, ","); got != "user,assistant,tool,tool,user,user" {
		t.Fatalf("roles = %s", got)
	}
	if s, _ := msgs[2].Content.(string); !strings.HasPrefix(s, "[image 1:") {
		t.Fatalf("tool message content = %v", msgs[2].Content)
	}
	parts, ok := msgs[4].Content.([]oaiContentPart)
	if !ok || len(parts) != 4 {
		t.Fatalf("synthetic user message content = %#v", msgs[4].Content)
	}
	if parts[0].Type != "text" || parts[0].Text != "Image 1 returned by shot (call call_1):" {
		t.Fatalf("first caption = %#v", parts[0])
	}
	if parts[1].Type != "image_url" || !strings.HasPrefix(parts[1].ImageURL.URL, "data:image/png;base64,") {
		t.Fatalf("first image = %#v", parts[1])
	}
	if parts[2].Text != "Image 2 returned by snap (call call_2):" || parts[3].Type != "image_url" {
		t.Fatalf("second image = %#v %#v", parts[2], parts[3])
	}
	if msgs[5].Content != "what do you see?" {
		t.Fatalf("last message = %#v", msgs[5])
	}
}

func TestOpenAIToolImagesAtEndOfHistory(t *testing.T) {
	o := &openAI{model: "m", vision: true}
	contents := runOfTwoTools(t)
	msgs := o.toMessages(&model.LLMRequest{Contents: contents[:3]})
	if len(msgs) != 5 || msgs[4].Role != "user" {
		t.Fatalf("want the image message after the tool run at the end, got %d messages", len(msgs))
	}
}

// stripMedia returns contents with the media refs removed from every
// function response.
func stripMedia(contents []*genai.Content) []*genai.Content {
	var out []*genai.Content
	for _, c := range contents {
		nc := &genai.Content{Role: c.Role}
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				resp := map[string]any{}
				for k, v := range p.FunctionResponse.Response {
					if k != toolmedia.Key {
						resp[k] = v
					}
				}
				fr := *p.FunctionResponse
				fr.Response = resp
				p = &genai.Part{FunctionResponse: &fr}
			}
			nc.Parts = append(nc.Parts, p)
		}
		out = append(out, nc)
	}
	return out
}

func TestOpenAIVisionOffAddsNothing(t *testing.T) {
	o := &openAI{model: "m"}
	contents := runOfTwoTools(t)
	with, _ := json.Marshal(o.buildRequest(&model.LLMRequest{Contents: contents}, false))
	without, _ := json.Marshal(o.buildRequest(&model.LLMRequest{Contents: stripMedia(contents)}, false))
	if string(with) != string(without) {
		t.Fatalf("vision off: request differs\nwith:    %s\nwithout: %s", with, without)
	}
}

func TestAnthropicVisionOffAddsNothing(t *testing.T) {
	a := &anthropic{model: "m"}
	contents := runOfTwoTools(t)
	with, _ := json.Marshal(a.buildRequest(&model.LLMRequest{Contents: contents}, false))
	without, _ := json.Marshal(a.buildRequest(&model.LLMRequest{Contents: stripMedia(contents)}, false))
	if string(with) != string(without) {
		t.Fatalf("vision off: request differs\nwith:    %s\nwithout: %s", with, without)
	}
}

func TestAnthropicToolResultImageBlocks(t *testing.T) {
	a := &anthropic{model: "m", vision: true}
	msgs := a.toMessages(&model.LLMRequest{Contents: runOfTwoTools(t)})
	if len(msgs) != 4 {
		t.Fatalf("want 4 messages, got %d", len(msgs))
	}
	results := msgs[2].Content
	if len(results) != 2 || results[0].Type != "tool_result" {
		t.Fatalf("tool results = %#v", results)
	}
	blocks, ok := results[0].ResultContent.([]antContentBlk)
	if !ok || len(blocks) != 2 {
		t.Fatalf("tool_result content = %#v", results[0].ResultContent)
	}
	if blocks[0].Type != "text" || !strings.HasPrefix(blocks[0].Text, "[image 1:") {
		t.Fatalf("text block = %#v", blocks[0])
	}
	if blocks[1].Type != "image" || blocks[1].Source == nil ||
		blocks[1].Source.Type != "base64" || blocks[1].Source.MediaType != "image/png" || blocks[1].Source.Data == "" {
		t.Fatalf("image block = %#v", blocks[1])
	}

	// A removed image becomes the removal text.
	got := toolResultContent(&genai.FunctionResponse{Name: "shot", Response: map[string]any{"output": "x"}},
		[]plannedImage{{Removed: true}})
	rb, ok := got.([]antContentBlk)
	if !ok || len(rb) != 2 || rb[1].Type != "text" || rb[1].Text != removedImageText {
		t.Fatalf("removed image content = %#v", got)
	}
}

func TestOpenAIRemovedImageText(t *testing.T) {
	// A history over the budget: the oldest run's image message carries the
	// removal text, the newest its image.
	dir := t.TempDir()
	raw := writePNG(t, filepath.Join(dir, "x.png"), 1000, 1000, true)
	size := base64.StdEncoding.EncodedLen(len(raw))
	n := toolImageHistoryMax/size + 2
	var contents []*genai.Content
	for i := 0; i < n; i++ {
		p := filepath.Join(dir, "x"+string(rune('a'+i))+".png")
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		id := "c" + string(rune('a'+i))
		contents = append(contents,
			&genai.Content{Role: "model", Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: id, Name: "shot"}}}},
			&genai.Content{Role: "user", Parts: []*genai.Part{toolResponse(id, "shot", "[image 1]", imageRef(p, 1))}})
	}
	o := &openAI{model: "m", vision: true}
	msgs := o.toMessages(&model.LLMRequest{Contents: contents})
	// The first run's image was removed: its image message is the removal text.
	parts := msgs[2].Content.([]oaiContentPart)
	if len(parts) != 1 || parts[0].Text != removedImageText {
		t.Fatalf("oldest image message = %#v", parts)
	}
	last := msgs[len(msgs)-1].Content.([]oaiContentPart)
	if len(last) != 2 || last[1].Type != "image_url" {
		t.Fatalf("newest image message = %#v", last)
	}
}

func TestMediaMissingFileFallsBackToText(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone.png")
	audio := toolmedia.MediaRef{Kind: "audio", MIME: "audio/wav", Path: missing, Index: 1}
	contents := []*genai.Content{
		{Role: "model", Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "c1", Name: "shot"}}}},
		{Role: "user", Parts: []*genai.Part{toolResponse("c1", "shot", "[image 1: saved to "+missing+"]", imageRef(missing, 1), audio)}},
	}
	o := &openAI{model: "m", vision: true}
	msgs := o.toMessages(&model.LLMRequest{Contents: contents})
	if len(msgs) != 2 || msgs[1].Role != "tool" || msgs[1].Content != "[image 1: saved to "+missing+"]" {
		t.Fatalf("openai messages = %#v", msgs)
	}
	a := &anthropic{model: "m", vision: true}
	am := a.toMessages(&model.LLMRequest{Contents: contents})
	if got := am[1].Content[0].ResultContent; got != "[image 1: saved to "+missing+"]" {
		t.Fatalf("anthropic tool_result content = %#v", got)
	}
}
