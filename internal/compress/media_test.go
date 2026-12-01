package compress

import (
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/toolmedia"
	"google.golang.org/genai"
)

func mediaResp(refs ...toolmedia.MediaRef) *genai.Part {
	r := map[string]any{"result": "ok"}
	if refs != nil {
		r[toolmedia.Key] = refs
	}
	return &genai.Part{FunctionResponse: &genai.FunctionResponse{Name: "shot", Response: r}}
}

func TestCountPartAddsImageTokens(t *testing.T) {
	img := toolmedia.MediaRef{Kind: "image", MIME: "image/png", File: "a.png", Path: "/tmp/a.png", Index: 1}
	aud := toolmedia.MediaRef{Kind: "audio", MIME: "audio/wav", File: "a.wav", Path: "/tmp/a.wav", Index: 1}
	base := CountPart(mediaResp())
	if got := CountPart(mediaResp(img, img)); got != base+3000 {
		t.Fatalf("2 images: got %d want %d", got, base+3000)
	}
	if got := CountPart(mediaResp(aud)); got != base {
		t.Fatalf("audio: got %d want %d", got, base)
	}
}

func TestSummaryTextElidesMedia(t *testing.T) {
	img := toolmedia.MediaRef{Kind: "image", MIME: "image/png", File: "a.png", Path: "/tmp/secret/a.png", Index: 1}
	c := []*genai.Content{{Role: "user", Parts: []*genai.Part{mediaResp(img)}}}
	out := renderTranscript(c)
	if !strings.Contains(out, "[image/png omitted]") || strings.Contains(out, "/tmp/secret") {
		t.Fatalf("unexpected transcript: %s", out)
	}
}
