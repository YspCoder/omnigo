package adapter

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/YspCoder/omnigo/dto"
	"github.com/YspCoder/omnigo/utils"
)

// Veo accepts at most three asset reference images per request.
const maxGoogleVideoReferenceImages = 3

// googleVideoFrames holds the image inputs of a Veo request. Callers pass them
// in Extra:
//
//	first_frame       string    start frame (image-to-video)
//	last_frame        string    end frame; requires first_frame
//	reference_images  []string  asset references (reference-to-video)
//
// Values may be HTTP(S) URLs or data URLs. Reference images cannot
// be combined with frames, matching the Veo task types.
type googleVideoFrames struct {
	first, last string
	references  []string
}

func googleVideoFramesFromRequest(r *dto.MediaRequest) (googleVideoFrames, error) {
	frames := googleVideoFrames{
		first:      strings.TrimSpace(utils.GetStringExtra(r.Extra, "first_frame")),
		last:       strings.TrimSpace(utils.GetStringExtra(r.Extra, "last_frame")),
		references: compactGoogleImageInputs(utils.GetStringSliceExtra(r.Extra, "reference_images")),
	}
	if frames.last != "" && frames.first == "" {
		return frames, fmt.Errorf("google video last_frame requires first_frame")
	}
	if len(frames.references) > 0 && frames.first != "" {
		return frames, fmt.Errorf("google video reference_images cannot be combined with first_frame or last_frame")
	}
	if len(frames.references) > maxGoogleVideoReferenceImages {
		return frames, fmt.Errorf("google video accepts at most %d reference_images", maxGoogleVideoReferenceImages)
	}
	return frames, nil
}

func (f googleVideoFrames) apply(ctx context.Context, httpClient *http.Client, instance map[string]any) error {
	for _, frame := range []struct{ key, url string }{{"image", f.first}, {"lastFrame", f.last}} {
		if frame.url != "" {
			image, err := googleVideoImage(ctx, httpClient, frame.url)
			if err != nil {
				return err
			}
			instance[frame.key] = image
		}
	}
	var references []map[string]any
	for _, raw := range f.references {
		image, err := googleVideoImage(ctx, httpClient, raw)
		if err != nil {
			return err
		}
		references = append(references, map[string]any{"image": image, "referenceType": "ASSET"})
	}
	if len(references) > 0 {
		instance["referenceImages"] = references
	}
	return nil
}

func googleVideoImage(ctx context.Context, httpClient *http.Client, raw string) (map[string]any, error) {
	part, err := googleImagePartFromInput(ctx, httpClient, raw)
	if err != nil {
		return nil, err
	}
	if part.InlineData == nil {
		return nil, fmt.Errorf("unsupported google video image input %q", raw)
	}
	return map[string]any{"bytesBase64Encoded": part.InlineData.Data, "mimeType": part.InlineData.MIMEType}, nil
}
