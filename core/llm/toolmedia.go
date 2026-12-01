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

// plannedImage is one tool image of the request: the model copy to send,
// Removed when the history budget dropped it, or Note (from modelImage) when
// the image cannot be sent at all (format, size).
type plannedImage struct {
	Ref     toolmedia.MediaRef
	Data    []byte
	MIME    string
	Removed bool
	Note    string
}

// planToolImages lists, per function response of contents, the tool images
// to send. Audio or a missing file adds nothing beyond the text line the tool
// output already holds; an image that cannot be sent (format, size) is listed
// with its Note so the model is told why it does not see it.
//
// The budget has hysteresis so the request prefix (and the prompt cache)
// stays stable: walking the images oldest to newest with a running kept
// total, an image that pushes the kept total over toolImageHistoryMax
// triggers a cut that removes the oldest still-kept images until the total
// is at most toolImageHistoryTarget. Earlier decisions change only at a cut.
//
// Removal is decided from sizes alone; only the kept images' bytes are held.
// A pure function of the contents and the files: the same history gives the
// same plan.
func planToolImages(contents []*genai.Content) map[*genai.FunctionResponse][]plannedImage {
	type slot struct {
		fr   *genai.FunctionResponse
		idx  int
		size int
	}
	plan := map[*genai.FunctionResponse][]plannedImage{}
	var all []slot
	var kept []int // indexes into all, oldest first
	keptTotal := 0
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
				data, mime, note, err := modelImage(ref.Path, ref.MIME)
				if err != nil {
					continue
				}
				if len(data) == 0 {
					if note != "" {
						plan[fr] = append(plan[fr], plannedImage{Ref: ref, Note: note})
					}
					continue
				}
				size := base64.StdEncoding.EncodedLen(len(data))
				plan[fr] = append(plan[fr], plannedImage{Ref: ref, MIME: mime})
				all = append(all, slot{fr, len(plan[fr]) - 1, size})
				kept = append(kept, len(all)-1)
				keptTotal += size
				if keptTotal > toolImageHistoryMax {
					for len(kept) > 0 && keptTotal > toolImageHistoryTarget {
						s := all[kept[0]]
						plan[s.fr][s.idx].Removed = true
						keptTotal -= s.size
						kept = kept[1:]
					}
				}
			}
		}
	}
	// Load the bytes of the kept images only (the model copy is cached on
	// disk by the first modelImage call). A file that vanished in between
	// falls back to its text line.
	for _, i := range kept {
		s := all[i]
		im := &plan[s.fr][s.idx]
		data, mime, note, err := modelImage(im.Ref.Path, im.Ref.MIME)
		if err != nil || len(data) == 0 {
			im.Note = note
			continue
		}
		im.Data, im.MIME = data, mime
	}
	for fr, ims := range plan {
		out := ims[:0]
		for _, im := range ims {
			if im.Removed || len(im.Data) > 0 || im.Note != "" {
				out = append(out, im)
			}
		}
		if len(out) == 0 {
			delete(plan, fr)
		} else {
			plan[fr] = out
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

// toolImageNoteText stands in for an image a vision model is not sent, saying
// why (the modelImage note).
func toolImageNoteText(im plannedImage, fr *genai.FunctionResponse) string {
	return fmt.Sprintf("Image %d returned by %s (call %s): %s", im.Ref.Index, fr.Name, firstNonEmpty(fr.ID, fr.Name), im.Note)
}
