package llm

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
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

// imageHistory writes n identical images of about 1 MiB of base64 and
// returns one tool-response content per image, plus that base64 size.
func imageHistory(t *testing.T, n int) ([]*genai.Content, int) {
	t.Helper()
	dir := t.TempDir()
	raw := writePNG(t, filepath.Join(dir, "src.png"), 512, 512, true)
	var contents []*genai.Content
	for i := 0; i < n; i++ {
		p := filepath.Join(dir, fmt.Sprintf("img-%02d.png", i))
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		contents = append(contents, &genai.Content{Role: "user", Parts: []*genai.Part{
			toolResponse(fmt.Sprintf("c%02d", i), "shot", "[image 1]", imageRef(p, 1)),
		}})
	}
	return contents, base64.StdEncoding.EncodedLen(len(raw))
}

// removedFlags returns, per content, whether its image was removed, and the
// base64 total of the kept images.
func removedFlags(t *testing.T, contents []*genai.Content, plan map[*genai.FunctionResponse][]plannedImage) ([]bool, int) {
	t.Helper()
	var flags []bool
	kept := 0
	for _, c := range contents {
		ims := plan[c.Parts[0].FunctionResponse]
		if len(ims) != 1 {
			t.Fatalf("want 1 planned image per response, got %d", len(ims))
		}
		if ims[0].Removed {
			if ims[0].Data != nil {
				t.Fatal("removed image still carries data")
			}
		} else {
			if len(ims[0].Data) == 0 {
				t.Fatal("kept image carries no data")
			}
			kept += base64.StdEncoding.EncodedLen(len(ims[0].Data))
		}
		flags = append(flags, ims[0].Removed)
	}
	return flags, kept
}

func TestPlanToolImagesBudget(t *testing.T) {
	const n = 40
	contents, size := imageHistory(t, n)
	if size < 900_000 || size > 1_200_000 {
		t.Fatalf("test image is %d base64 chars, want about 1 MiB", size)
	}

	var prev []bool
	prevRemoved, cuts := 0, 0
	for k := 1; k <= n; k++ {
		flags, kept := removedFlags(t, contents[:k], planToolImages(contents[:k]))
		if kept > toolImageHistoryMax {
			t.Fatalf("k=%d: kept %d over the %d budget", k, kept, toolImageHistoryMax)
		}
		removed := 0
		for _, r := range flags {
			if r {
				removed++
			}
		}
		if removed != prevRemoved {
			// A cut: it must have happened because image k crossed the
			// budget, and it brings the kept total under the target.
			cuts++
			if (k-prevRemoved)*size <= toolImageHistoryMax {
				t.Fatalf("k=%d: cut although the kept total did not cross the budget", k)
			}
			if kept > toolImageHistoryTarget {
				t.Fatalf("k=%d: cut left %d kept, over the %d target", k, kept, toolImageHistoryTarget)
			}
		} else if prev != nil && !reflect.DeepEqual(flags[:k-1], prev) {
			t.Fatalf("k=%d: earlier decisions changed without a cut", k)
		}
		for i := 0; i < removed; i++ {
			if !flags[i] {
				t.Fatalf("k=%d: removed images are not the oldest", k)
			}
		}
		prev, prevRemoved = flags, removed
	}
	// About one cut per 10 MiB of new images after the first 25 MiB.
	if cuts < 1 || cuts > 3 {
		t.Fatalf("%d cuts over %d images of ~1 MiB, want 1-3", cuts, n)
	}

	plan := planToolImages(contents)
	if !reflect.DeepEqual(plan, planToolImages(contents)) {
		t.Fatal("the plan differs between two calls on the same history")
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

func TestCacheBreakpointOnTextOfImageMessage(t *testing.T) {
	o := &openAI{model: "m", vision: true, promptCache: true}
	contents := runOfTwoTools(t)
	r := o.buildRequest(&model.LLMRequest{Contents: contents[:3]}, false)
	last := r.Messages[len(r.Messages)-1]
	parts, ok := last.Content.([]oaiContentPart)
	if !ok || len(parts) != 4 {
		t.Fatalf("last message = %#v", last.Content)
	}
	for i, p := range parts {
		want := i == 2 // the caption before the last image
		if (p.CacheControl != nil) != want {
			t.Fatalf("part %d (%s): cache_control = %v, want only on the last text part", i, p.Type, p.CacheControl)
		}
	}
}

func TestCacheBreakpointOnLastPartOfUserImageMessage(t *testing.T) {
	o := &openAI{model: "m", promptCache: true}
	contents := []*genai.Content{{Role: "user", Parts: []*genai.Part{
		{Text: "what is this?"},
		{InlineData: &genai.Blob{MIMEType: "image/png", Data: []byte("png")}},
	}}}
	r := o.buildRequest(&model.LLMRequest{Contents: contents}, false)
	parts, ok := r.Messages[len(r.Messages)-1].Content.([]oaiContentPart)
	if !ok || len(parts) != 2 {
		t.Fatalf("last message = %#v", r.Messages[len(r.Messages)-1].Content)
	}
	if parts[0].CacheControl != nil || parts[1].Type != "image_url" || parts[1].CacheControl == nil {
		t.Fatalf("want the breakpoint on the last (image) part only, got %#v", parts)
	}
}

// webpRun is a tool run that returned one WebP image, a format modelImage
// does not send.
func webpRun(t *testing.T) []*genai.Content {
	t.Helper()
	p := filepath.Join(t.TempDir(), "shot.webp")
	if err := os.WriteFile(p, []byte("RIFF\x1a\x00\x00\x00WEBPVP8 not really"), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := toolmedia.MediaRef{Kind: "image", MIME: "image/webp", File: filepath.Base(p), Path: p, Index: 1}
	return []*genai.Content{
		{Role: "model", Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "shot"}}}},
		{Role: "user", Parts: []*genai.Part{toolResponse("call_1", "shot", "[image 1: image/webp, saved to "+p+"]", ref)}},
	}
}

const webpNote = "Image 1 returned by shot (call call_1): " + noteFormat

func TestOpenAIUnsentImageNote(t *testing.T) {
	o := &openAI{model: "m", vision: true}
	msgs := o.toMessages(&model.LLMRequest{Contents: webpRun(t)})
	if len(msgs) != 3 || !msgs[2].toolImages {
		t.Fatalf("messages = %#v", msgs)
	}
	parts, ok := msgs[2].Content.([]oaiContentPart)
	if !ok || len(parts) != 1 || parts[0].Type != "text" || parts[0].Text != webpNote {
		t.Fatalf("synthetic message = %#v", msgs[2].Content)
	}

	// Vision off: no synthetic message.
	off := (&openAI{model: "m"}).toMessages(&model.LLMRequest{Contents: webpRun(t)})
	if len(off) != 2 {
		t.Fatalf("vision off: messages = %#v", off)
	}
}

func TestAnthropicUnsentImageNote(t *testing.T) {
	a := &anthropic{model: "m", vision: true}
	msgs := a.toMessages(&model.LLMRequest{Contents: webpRun(t)})
	blocks, ok := msgs[1].Content[0].ResultContent.([]antContentBlk)
	if !ok || len(blocks) != 2 || blocks[1].Type != "text" || blocks[1].Text != webpNote {
		t.Fatalf("tool_result content = %#v", msgs[1].Content[0].ResultContent)
	}

	off := (&anthropic{model: "m"}).toMessages(&model.LLMRequest{Contents: webpRun(t)})
	if s, ok := off[1].Content[0].ResultContent.(string); !ok || !strings.HasPrefix(s, "[image 1:") {
		t.Fatalf("vision off: tool_result content = %#v", off[1].Content[0].ResultContent)
	}
}
