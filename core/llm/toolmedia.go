package llm

import (
	"encoding/base64"
	"fmt"

	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/toolmedia"
)

// Images a tool returned (toolmedia refs in a function response) are sent to
// a vision model by the openai and anthropic adapters. The gemini provider
// goes through ADK's own adapter and sees only the text line naming each
// image: sending them there is a follow-up.

const (
	// toolImageHistoryMax is the total base64 size of the tool images of
	// one request above which the oldest are removed (25 MiB).
	toolImageHistoryMax = 26214400
	// toolImageHistoryTarget is what the removal brings the total back
	// under (15 MiB).
	toolImageHistoryTarget = 15728640

	removedImageText = "[This image was removed to reduce the request size and is no longer visible. Do not make claims about its contents from memory. If needed, retrieve it again.]"
)

// plannedImage is one tool image of the request: the model copy to send, or
// Removed when the history budget dropped it.
type plannedImage struct {
	Ref     toolmedia.MediaRef
	Data    []byte
	MIME    string
	Removed bool
}

// planToolImages lists, per function response of contents, the tool images
// to send. Only images whose model copy loads are listed: audio, a missing
// file or an image that cannot be sent (format, size) adds nothing beyond the
// text line the tool output already holds. When the base64 total exceeds
// toolImageHistoryMax, the oldest images are marked Removed until the kept
// total is at most toolImageHistoryTarget. A pure function of the contents
// and the files: the same history gives the same plan.
func planToolImages(contents []*genai.Content) map[*genai.FunctionResponse][]plannedImage {
	type slot struct {
		fr  *genai.FunctionResponse
		idx int
	}
	plan := map[*genai.FunctionResponse][]plannedImage{}
	var order []slot
	var sizes []int
	total := 0
	for _, c := range contents {
		if c == nil {
			continue
		}
		for _, p := range c.Parts {
			if p == nil || p.FunctionResponse == nil {
				continue
			}
			fr := p.FunctionResponse
			for _, ref := range toolmedia.Refs(fr.Response) {
				if ref.Kind != "image" {
					continue
				}
				data, mime, _, err := modelImage(ref.Path, ref.MIME)
				if err != nil || len(data) == 0 {
					continue
				}
				plan[fr] = append(plan[fr], plannedImage{Ref: ref, Data: data, MIME: mime})
				size := base64.StdEncoding.EncodedLen(len(data))
				order = append(order, slot{fr, len(plan[fr]) - 1})
				sizes = append(sizes, size)
				total += size
			}
		}
	}
	if total > toolImageHistoryMax {
		for i := 0; i < len(order) && total > toolImageHistoryTarget; i++ {
			im := &plan[order[i].fr][order[i].idx]
			im.Removed = true
			im.Data = nil
			total -= sizes[i]
		}
	}
	return plan
}

// dataURL is the image as an OpenAI image_url value.
func (im plannedImage) dataURL() string {
	return fmt.Sprintf("data:%s;base64,%s", im.MIME, base64.StdEncoding.EncodeToString(im.Data))
}

// toolImageCaption introduces one image in the user message that carries a
// tool's images on the OpenAI path.
func toolImageCaption(im plannedImage, fr *genai.FunctionResponse) string {
	return fmt.Sprintf("Image %d returned by %s (call %s):", im.Ref.Index, fr.Name, firstNonEmpty(fr.ID, fr.Name))
}
