package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/YspCoder/omnigo/dto"
	"github.com/YspCoder/omnigo/utils"
	"google.golang.org/genai"
)

// genai v1.81 removed the Gemini Developer API prediction methods. Keep the
// existing Imagen and Veo wire formats for endpoints that serve those models.
func googlePredict(ctx context.Context, c *genai.Client, r *dto.MediaRequest, method string, params map[string]any, out any) error {
	model := strings.TrimSpace(r.Model)
	collection := "models/"
	if strings.HasPrefix(model, "tunedModels/") {
		collection = "tunedModels/"
	}
	model = strings.TrimPrefix(model, collection)
	if model == "" || strings.ContainsAny(model, "/?&#") || strings.Contains(model, "..") {
		return fmt.Errorf("invalid google model %q", r.Model)
	}
	cfg := c.ClientConfig()
	endpoint := strings.TrimRight(cfg.HTTPOptions.BaseURL, "/") + "/" + cfg.HTTPOptions.APIVersion + "/" + collection + url.PathEscape(model) + ":" + method
	headers := cfg.HTTPOptions.Headers.Clone()
	if headers.Get("x-goog-api-key") == "" {
		headers.Set("x-goog-api-key", cfg.APIKey)
	}
	instance := map[string]any{"prompt": utils.MediaPromptWithSystem(r)}
	if r.Type == dto.MediaTypeVideo {
		frames, err := googleVideoFramesFromRequest(r)
		if err != nil {
			return err
		}
		if err := frames.apply(ctx, cfg.HTTPClient, instance); err != nil {
			return err
		}
	}
	payload := map[string]any{"instances": []map[string]any{instance}}
	if r.N > 0 {
		params["sampleCount"] = r.N
	}
	if len(params) > 0 {
		payload["parameters"] = params
	}
	response, err := googleJSONRequest(ctx, cfg.HTTPClient, http.MethodPost, endpoint, headers, payload)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return json.NewDecoder(response.Body).Decode(out)
}

func googleImagen(ctx context.Context, c *genai.Client, r *dto.MediaRequest) (*dto.MediaResponse, error) {
	params := map[string]any{}
	ratio, size := normalizeGoogleImageShape(r.Size, r.Resolution)
	if ratio != "" {
		params["aspectRatio"] = ratio
	}
	if size != "" {
		params["sampleImageSize"] = size
	}
	if r.ResponseFormat != "" {
		params["outputOptions"] = map[string]string{"mimeType": r.ResponseFormat}
	}
	var response struct {
		Predictions []struct {
			Data     string `json:"bytesBase64Encoded"`
			MIMEType string `json:"mimeType"`
			URI      string `json:"gcsUri"`
		} `json:"predictions"`
	}
	if err := googlePredict(ctx, c, r, "predict", params, &response); err != nil {
		return nil, err
	}
	result := &dto.MediaResponse{}
	for _, img := range response.Predictions {
		result.Data = append(result.Data, dto.ImageData{B64JSON: img.Data, MIMEType: img.MIMEType, URL: img.URI})
	}
	if len(result.Data) > 0 {
		result.URL = result.Data[0].URL
	}
	return result, nil
}

func googleVeo(ctx context.Context, c *genai.Client, r *dto.MediaRequest) (*genai.GenerateVideosOperation, error) {
	_, audio := utils.GetBoolExtra(r.Extra, "generate_audio")
	if audio || r.Fps > 0 || r.Seed != 0 || utils.GetStringExtra(r.Extra, "output_gcs_uri") != "" {
		return nil, fmt.Errorf("google Gemini Developer API does not support generate_audio, fps, seed or output_gcs_uri for Veo prediction")
	}
	params := map[string]any{}
	for key, value := range map[string]string{
		"aspectRatio": r.Size, "resolution": r.Resolution,
		"negativePrompt":   utils.GetStringExtra(r.Extra, "negative_prompt"),
		"personGeneration": utils.GetStringExtra(r.Extra, "person_generation"),
	} {
		if value != "" {
			params[key] = value
		}
	}
	if duration, ok := intValue(r.Duration); ok && duration > 0 {
		params["durationSeconds"] = duration
	}
	if enhance, _ := utils.GetBoolExtra(r.Extra, "enhance_prompt"); enhance {
		params["enhancePrompt"] = true
	}
	var wire struct {
		genai.GenerateVideosOperation
		Response struct {
			GenerateVideoResponse struct {
				GeneratedSamples []struct {
					Video struct {
						URI      string `json:"uri"`
						Bytes    []byte `json:"encodedVideo"`
						MIMEType string `json:"encoding"`
					} `json:"video"`
				} `json:"generatedSamples"`
			} `json:"generateVideoResponse"`
		} `json:"response"`
	}
	if err := googlePredict(ctx, c, r, "predictLongRunning", params, &wire); err != nil {
		return nil, err
	}
	op := &wire.GenerateVideosOperation
	if samples := wire.Response.GenerateVideoResponse.GeneratedSamples; len(samples) > 0 {
		video := samples[0].Video
		op.Response = &genai.GenerateVideosResponse{GeneratedVideos: []*genai.GeneratedVideo{{Video: &genai.Video{URI: video.URI, MIMEType: video.MIMEType, VideoBytes: video.Bytes}}}}
	}
	return op, nil
}
