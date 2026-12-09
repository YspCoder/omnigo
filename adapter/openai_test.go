package adapter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/YspCoder/omnigo/dto"
)

func TestOpenAISVGGenerationAndEdit(t *testing.T) {
	const image = "data:image/png;base64,aGVsbG8="
	const result = `{"data":[{"b64_json":"PHN2Zy8+"}],"output_format":"svg","usage":{"total_tokens":10},"svg_usage":{"model":"author","total_tokens":7}}`
	for _, edit := range []bool{false, true} {
		request := &dto.MediaRequest{Type: dto.MediaTypeImage, Model: "gpt-image-2.6-flare", Prompt: "Draw an icon", Extra: map[string]any{
			"output_format": "svg", "complexity": "low", "svg": map[string]any{"model": "author", "reasoning": map[string]string{"effort": "high"}},
		}, Options: map[string]any{"complexity": "medium"}}
		if edit {
			request.Extra["image"], request.Extra["markup"] = image, image
		}
		cfg := &ProviderConfig{APIKey: "test", BaseURL: "https://example.invalid", HTTPClient: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
			if edit {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Fatal(err)
				}
				defer r.MultipartForm.RemoveAll()
				if r.URL.Path != "/images/edits" || r.FormValue("output_format") != "svg" || r.FormValue("svg[model]") != "author" || r.FormValue("svg[reasoning][effort]") != "high" || r.FormValue("complexity") != "medium" || len(r.MultipartForm.File["markup"]) != 1 {
					t.Fatalf("edit request %s %+v", r.URL, r.MultipartForm)
				}
			} else {
				var body struct {
					Format     string `json:"output_format"`
					Complexity string
					SVG        struct {
						Model     string
						Reasoning struct{ Effort string }
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if r.URL.Path != "/images/generations" || body.Format != "svg" || body.Complexity != "medium" || body.SVG.Model != "author" || body.SVG.Reasoning.Effort != "high" {
					t.Fatalf("generation request %s %+v", r.URL, body)
				}
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(result))}, nil
		})}}
		resp, err := (&OpenAIAdaptor{}).Media(t.Context(), cfg, request)
		if err != nil {
			t.Fatal(err)
		}
		svgUsage, _ := resp.Metadata["svg_usage"].(json.RawMessage)
		if len(resp.Data) != 1 || resp.Data[0].B64JSON != "PHN2Zy8+" || resp.Data[0].MIMEType != "image/svg+xml" || resp.Usage.TotalTokens != 10 || string(svgUsage) != `{"model":"author","total_tokens":7}` {
			t.Fatalf("SVG response %+v", resp)
		}
	}
}

func TestOpenAIImageSynchronousFormats(t *testing.T) {
	for _, format := range []string{"svg", "gif"} {
		request := &dto.MediaRequest{Type: dto.MediaTypeImage, Extra: map[string]any{"output_format": format}}
		calls := 0
		cfg := streamTestConfig("", "text/event-stream", &calls)
		if _, err := (&OpenAIAdaptor{}).StreamMedia(t.Context(), cfg, request); err == nil || calls != 0 {
			t.Fatalf("stream %s: calls=%d err=%v", format, calls, err)
		}
	}
}

func TestOpenAIImagePreservesUsage(t *testing.T) {
	const body = `{"created":1,"data":[{"b64_json":"aGVsbG8="}],"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30,"input_tokens_details":{"text_tokens":6,"image_tokens":4},"output_tokens_details":{"text_tokens":1,"image_tokens":19}}}`
	calls := 0
	response, err := (&OpenAIAdaptor{}).Media(context.Background(), streamTestConfig(body, "application/json", &calls), &dto.MediaRequest{
		Type: dto.MediaTypeImage, Model: "gpt-image-1", Prompt: "test image",
	})
	if err != nil {
		t.Fatal(err)
	}
	usage := response.Usage
	if usage.PromptTokens != 10 || usage.CompletionTokens != 20 || usage.TotalTokens != 30 {
		t.Fatalf("image usage = %+v", usage)
	}
	if string(usage.PromptTokensDetails["image_tokens"]) != "4" || string(usage.CompletionTokensDetails["image_tokens"]) != "19" {
		t.Fatalf("image token details = %+v", usage.UsageDetails)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(usage.RawUsage, &raw); err != nil || len(raw["input_tokens_details"]) == 0 || len(raw["output_tokens_details"]) == 0 {
		t.Fatalf("native image usage = %s, error = %v", usage.RawUsage, err)
	}
}

func TestOpenAIResponsesReportsTokenLimit(t *testing.T) {
	const body = `{"id":"resp_test","model":"test-model","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"partial"}]}],"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}}`
	calls := 0
	config := streamTestConfig(body, "application/json", &calls)
	config.ChatProtocol = "responses"
	response, err := (&OpenAIAdaptor{}).Chat(context.Background(), config, &dto.MediaRequest{
		Model: "test-model", MaxTokens: 20, Messages: []dto.Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != "incomplete" || len(response.Choices) != 1 || response.Choices[0].FinishReason != "length" || response.Text != "partial" {
		t.Fatalf("incomplete response = %+v", response)
	}
}

func TestOpenAIResponsesFailurePreservesUsage(t *testing.T) {
	for _, tc := range []struct {
		name, errorJSON, code, message string
	}{
		{"reported error", `{"code":"server_error","message":"generation failed"}`, "server_error", "generation failed"},
		{"missing message", `{"code":"server_error"}`, "server_error", "response failed"},
		{"missing error", `null`, "", "response failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"id":"resp_failed","model":"test-model","status":"failed","usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30},"error":` + tc.errorJSON + `}`
			calls := 0
			config := streamTestConfig(body, "application/json", &calls)
			config.ChatProtocol = "responses"
			response, err := (&OpenAIAdaptor{}).Chat(context.Background(), config, &dto.MediaRequest{
				Model: "test-model", Messages: []dto.Message{{Role: "user", Content: "hello"}},
			})
			if err == nil || response == nil {
				t.Fatalf("failed response = %+v, error = %v", response, err)
			}
			if response.ID != "resp_failed" || response.Status != "failed" || response.ErrorCode != tc.code || response.ErrorMessage != tc.message {
				t.Fatalf("failure details = %+v", response)
			}
			if response.Usage.PromptTokens != 10 || response.Usage.CompletionTokens != 20 || response.Usage.TotalTokens != 30 || len(response.Usage.RawUsage) == 0 {
				t.Fatalf("failure usage = %+v", response.Usage)
			}
		})
	}
}
