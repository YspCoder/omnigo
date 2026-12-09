package adapter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/YspCoder/omnigo/dto"
	"google.golang.org/genai"
)

func TestGoogleNanoBananaMedia(t *testing.T) {
	const model = "gemini-nano-banana-3"
	const wire = `{"candidates":[{"content":{"parts":[{"text":"layers"},{"inlineData":{"data":"YQ==","mimeType":"image/svg+xml"}},{"text":"preview"},{"inlineData":{"data":"Yg==","mimeType":"image/png"}}]}}]}`
	request := &dto.MediaRequest{Type: dto.MediaTypeImage, Model: model, Resolution: "8K", Prompt: "Draw a poster", Extra: map[string]any{"image_task": "SVG_LAYERING"}}
	cfg := &ProviderConfig{APIKey: "test", HTTPClient: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			GenerationConfig genai.GenerateContentConfig
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if img := body.GenerationConfig.ImageConfig; img == nil || img.Task != genai.ImageTaskSvgLayering || img.ImageSize != "8K" {
			t.Fatalf("image config = %+v", img)
		}
		data, mime := wire, "application/json"
		switch r.URL.Path {
		case "/v1beta/models/" + model + ":generateContent":
		case "/v1beta/models/" + model + ":streamGenerateContent":
			data, mime = "data: "+wire+"\n\n", "text/event-stream"
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(strings.NewReader(data))}, nil
	})}}
	a := &GoogleAdaptor{}
	result, err := a.Media(t.Context(), cfg, request)
	if err != nil {
		t.Fatal(err)
	}
	parts := result.Metadata["content_parts"].([]map[string]any)
	if len(parts) != 4 || parts[1]["image_index"] != 0 || parts[2]["text"] != "preview" || len(result.Data) != 2 || result.Data[0].MIMEType != "image/svg+xml" || result.Data[1].MIMEType != "image/png" {
		t.Fatalf("response = %+v", result)
	}
	stream, err := a.StreamMedia(t.Context(), cfg, request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for _, want := range []string{"layers", "YQ==", "preview", "Yg=="} {
		token, err := stream.Next(t.Context())
		if err != nil || token.Text != want {
			t.Fatalf("want %s, got %+v, %v", want, token, err)
		}
	}
}

func TestGoogleNanoBananaImageOptions(t *testing.T) {
	const image = "data:image/png;base64,YQ=="
	request := &dto.MediaRequest{Type: dto.MediaTypeImage, Size: "1536X1024", Extra: map[string]any{
		"image": image, "mask": image, "image_background": "transparent",
		"web_search": true, "image_search": true, "thinking_level": "high",
	}}
	a := &GoogleAdaptor{}
	cfg, err := a.toImgContentCfg(request)
	if err != nil || cfg.ImageConfig.ImageSize != "1536x1024" || cfg.ImageConfig.Background != genai.BackgroundTransparent || cfg.ThinkingConfig.ThinkingLevel != genai.ThinkingLevelHigh {
		t.Fatalf("config=%+v error=%v", cfg, err)
	}
	if types := cfg.Tools[0].GoogleSearch.SearchTypes; types.WebSearch == nil || types.ImageSearch == nil {
		t.Fatalf("search types=%+v", types)
	}
	contents, err := a.toMediaPromptContents(t.Context(), nil, request)
	if err != nil || len(contents[0].Parts) != 2 || contents[0].Parts[0].ImageMetadata.ReferenceType != genai.ImageReferenceTypeBaseImage || contents[0].Parts[1].ImageMetadata.ReferenceType != genai.ImageReferenceTypeMask {
		t.Fatalf("masked input=%+v error=%v", contents, err)
	}
	request.Resolution = "16:9"
	if _, err := a.toImgContentCfg(request); err == nil {
		t.Fatal("accepted pixel dimensions with an aspect ratio")
	}
	request.Size, request.Resolution = "", "4K"
	request.Extra = map[string]any{"image": image, "image_task": "UPSCALE"}
	cfg, err = a.toImgContentCfg(request)
	if err != nil || !slices.Equal(cfg.ResponseModalities, []string{"IMAGE"}) {
		t.Fatalf("upscale config=%+v error=%v", cfg, err)
	}
	payload, err := googleInteractionPayload(request, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(payload)
	for _, field := range []string{`"task":"upscale"`, `"image_size":"4K"`, `"type":"user_input"`, `"data":"YQ=="`} {
		if !strings.Contains(string(raw), field) {
			t.Fatalf("missing %s in %s", field, raw)
		}
	}
}

func TestGoogleClientUsesConfiguredBaseURL(t *testing.T) {
	const baseURL = "https://gateway.example.com/gemini/"

	client, err := (&GoogleAdaptor{}).getClient(context.Background(), &ProviderConfig{
		APIKey:  "test-api-key",
		BaseURL: "  " + baseURL + "  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := client.ClientConfig().HTTPOptions.BaseURL; got != baseURL {
		t.Fatalf("base URL = %q, want %q", got, baseURL)
	}
}

func TestGoogleVideoDownloadCancellation(t *testing.T) {
	for _, operation := range []string{"media", "task status"} {
		for _, deadline := range []bool{false, true} {
			mode := "cancel"
			if deadline {
				mode = "deadline"
			}
			t.Run(operation+"/"+mode, func(t *testing.T) {
				started, released := make(chan struct{}, 1), make(chan struct{}, 1)
				shutdown := make(chan struct{})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if !strings.Contains(r.URL.Path, ":download") {
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, `{"name":"operations/video-1","done":true,"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":"files/video-1"}}]}}}`)
						return
					}
					w.Header().Set("Content-Type", "video/mp4")
					w.(http.Flusher).Flush()
					started <- struct{}{}
					select {
					case <-r.Context().Done():
						released <- struct{}{}
					case <-shutdown:
					}
				}))
				defer server.Close()
				defer close(shutdown)
				ctx, cancel := context.WithCancel(context.Background())
				wantErr := context.Canceled
				if deadline {
					cancel()
					ctx, cancel = context.WithTimeout(context.Background(), 150*time.Millisecond)
					wantErr = context.DeadlineExceeded
				}
				defer cancel()
				cfg := &ProviderConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client()}
				result := make(chan error, 1)
				go func() {
					adaptor := &GoogleAdaptor{}
					var err error
					if operation == "media" {
						_, err = adaptor.Media(ctx, cfg, &dto.MediaRequest{Type: dto.MediaTypeVideo, Model: "test-model", Prompt: "hello"})
					} else {
						_, err = adaptor.TaskStatus(ctx, cfg, "operations/video-1")
					}
					result <- err
				}()
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					t.Fatal("video download did not start")
				}
				if !deadline {
					cancel()
				}
				select {
				case err := <-result:
					if !errors.Is(err, wantErr) {
						t.Fatalf("download error = %v, want %v", err, wantErr)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("video download did not unblock")
				}
				select {
				case <-released:
				case <-time.After(2 * time.Second):
					t.Fatal("upstream download was not cancelled")
				}
			})
		}
	}
}

func TestGoogleVideoPayloadPreservesFallbacks(t *testing.T) {
	for _, tc := range []struct {
		name       string
		inline     bool
		status     int
		redirect   bool
		wantBase64 string
		wantCalls  int
	}{
		{"forbidden", false, http.StatusForbidden, false, "", 1},
		{"download", false, http.StatusOK, false, base64.StdEncoding.EncodeToString([]byte("video")), 1},
		{"redirect", false, http.StatusOK, true, base64.StdEncoding.EncodeToString([]byte("video")), 2},
		{"inline", true, http.StatusOK, false, base64.StdEncoding.EncodeToString([]byte("video")), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, closed := 0, 0
			adaptor := &GoogleAdaptor{}
			client, err := adaptor.getClient(context.Background(), &ProviderConfig{
				APIKey:  "test-key",
				Headers: map[string]string{"X-Tenant-ID": "tenant"},
				HTTPClient: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Header.Get("X-Goog-Api-Key") != "test-key" || r.Header.Get("X-Tenant-ID") != "tenant" {
						t.Errorf("download headers = %v", r.Header)
					}
					status, header, body := tc.status, make(http.Header), "video"
					if tc.status == http.StatusForbidden {
						body = "forbidden"
					}
					if tc.redirect && calls == 1 {
						status = http.StatusFound
						header.Set("Location", "/video-result")
					}
					return &http.Response{StatusCode: status, Header: header, Body: &googleVideoTestBody{Reader: strings.NewReader(body), closed: &closed}, Request: r}, nil
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			video := &genai.Video{URI: "files/video-1"}
			if tc.inline {
				video.VideoBytes = []byte("video")
			}
			url, encoded, mimeType, err := adaptor.googleVideoPayload(context.Background(), client, &genai.GenerateVideosResponse{
				GeneratedVideos: []*genai.GeneratedVideo{{Video: video}},
			})
			if err != nil || url != video.URI || encoded != tc.wantBase64 || mimeType != "video/mp4" || calls != tc.wantCalls || closed != tc.wantCalls {
				t.Fatalf("url=%q base64=%q mime=%q calls=%d closed=%d error=%v", url, encoded, mimeType, calls, closed, err)
			}
			if !tc.inline && len(video.VideoBytes) != 0 {
				t.Fatal("download mutated the source video")
			}
		})
	}
}

type googleVideoTestBody struct {
	io.Reader
	closed *int
}

func (b *googleVideoTestBody) Close() error {
	*b.closed++
	return nil
}

func TestSDKStreamCancellation(t *testing.T) {
	for _, provider := range []string{"google", "google-image", "google-video", "google-interactions", "ark-text", "ark-image"} {
		for _, mode := range []string{"deadline", "close"} {
			t.Run(provider+"/"+mode, func(t *testing.T) {
				started, released := make(chan struct{}), make(chan struct{})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if provider == "google-video" && r.Method == http.MethodPost {
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, `{"name":"operations/video-1","done":false}`)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
					close(started)
					<-r.Context().Done()
					close(released)
				}))
				defer server.Close()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				cfg := &ProviderConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client()}
				request := &dto.MediaRequest{Model: "test-model", Messages: []dto.Message{{Role: "user", Content: "hello"}}}
				var stream dto.TokenStream
				var err error
				switch provider {
				case "google":
					stream, err = (&GoogleAdaptor{}).Stream(ctx, cfg, request)
				case "google-image", "google-video", "google-interactions":
					request.Type, request.Model = dto.MediaTypeImage, "gemini-image"
					if provider == "google-video" {
						request.Type, request.Model = dto.MediaTypeVideo, "veo-test"
					} else if provider == "google-interactions" {
						cfg.ChatProtocol = "interactions"
					}
					stream, err = (&GoogleAdaptor{}).StreamMedia(ctx, cfg, request)
				case "ark-text":
					stream, err = (&ArkAdaptor{}).Stream(ctx, cfg, request)
				case "ark-image":
					request.Type = dto.MediaTypeImage
					stream, err = (&ArkAdaptor{}).StreamMedia(ctx, cfg, request)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				nextCtx := context.Background()
				if mode == "deadline" {
					var stop context.CancelFunc
					nextCtx, stop = context.WithTimeout(nextCtx, 150*time.Millisecond)
					defer stop()
				}
				result := make(chan error, 1)
				go func() {
					_, err := stream.Next(nextCtx)
					result <- err
				}()
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					t.Fatal("stream request did not start")
				}
				if mode == "close" {
					if err := stream.Close(); err != nil {
						t.Fatal(err)
					}
				}
				select {
				case err := <-result:
					if err == nil || (mode == "deadline" && !errors.Is(err, context.DeadlineExceeded)) {
						t.Fatalf("Next error = %v", err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("Next did not unblock")
				}
				select {
				case <-released:
				case <-time.After(2 * time.Second):
					t.Fatal("upstream request was not cancelled")
				}
				if token, err := stream.Next(context.Background()); token != nil || !errors.Is(err, io.EOF) {
					t.Fatalf("closed stream returned token=%+v error=%v", token, err)
				}
			})
		}
	}
}
