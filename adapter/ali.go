// Package adapter provides Alibaba DashScope adaptor implementation.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/YspCoder/omnigo/dto"
	"github.com/YspCoder/omnigo/utils"
)

const (
	aliCompatibleBaseURL = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	aliNativeBaseURL     = "https://dashscope.aliyuncs.com"

	aliImageSyncEndpoint     = "/api/v1/services/aigc/multimodal-generation/generation"
	aliImageAsyncEndpoint    = "/api/v1/services/aigc/text2image/image-synthesis"
	aliImageNewAsyncEndpoint = "/api/v1/services/aigc/image-generation/generation"
	aliVideoEndpoint         = "/api/v1/services/aigc/video-generation/video-synthesis"
	aliImageToVideoEndpoint  = "/api/v1/services/aigc/image2video/video-synthesis"
	aliTaskEndpoint          = "/api/v1/tasks/"
)

const (
	aliImageModeSync      = "sync-image"
	aliImageModeAsyncV1   = "async-image-v1"
	aliImageModeAsyncV2   = "async-image-v2"
	aliVideoModeText      = "text-to-video"
	aliVideoModeImage     = "image-to-video"
	aliVideoModeKeyframe  = "keyframe-to-video"
	aliVideoModeReference = "reference-to-video"
	aliVideoModeAnimate   = "animate-mix"
	aliVideoModeAvatar    = "speech-to-video"
	aliVideoModeEdit      = "edit"
	aliVideoModeExtend    = "extend"
)

var aliImageModeEndpoint = map[string]string{
	aliImageModeSync:    aliImageSyncEndpoint,
	aliImageModeAsyncV1: aliImageAsyncEndpoint,
	aliImageModeAsyncV2: aliImageNewAsyncEndpoint,
}

var aliVideoModeEndpoint = map[string]string{
	aliVideoModeText:      aliVideoEndpoint,
	aliVideoModeImage:     aliImageToVideoEndpoint,
	aliVideoModeKeyframe:  aliImageToVideoEndpoint,
	aliVideoModeReference: aliVideoEndpoint,
	aliVideoModeAnimate:   aliImageToVideoEndpoint,
	aliVideoModeAvatar:    aliImageToVideoEndpoint,
}

// AliAdaptor converts requests and responses for DashScope APIs.
// Text generation uses the OpenAI-compatible endpoint, while image/video use native endpoints.
type AliAdaptor struct{}

type aliTaskCreateResponse struct {
	RequestID string          `json:"request_id"`
	Usage     json.RawMessage `json:"usage"`
	Output    struct {
		TaskID        string `json:"task_id"`
		TaskStatus    string `json:"task_status"`
		SubmitTime    string `json:"submit_time"`
		ScheduledTime string `json:"scheduled_time"`
		EndTime       string `json:"end_time"`
		Code          string `json:"code"`
		Message       string `json:"message"`
	} `json:"output"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type aliTaskStatusEnvelope struct {
	RequestID string `json:"request_id"`
	Output    struct {
		TaskID        string                   `json:"task_id"`
		TaskStatus    string                   `json:"task_status"`
		SubmitTime    string                   `json:"submit_time"`
		ScheduledTime string                   `json:"scheduled_time"`
		EndTime       string                   `json:"end_time"`
		Results       []map[string]interface{} `json:"results"`
		ResultURL     string                   `json:"result_url"`
		VideoURL      string                   `json:"video_url"`
		OrigPrompt    string                   `json:"orig_prompt"`
		ActualPrompt  string                   `json:"actual_prompt"`
		Code          string                   `json:"code"`
		Message       string                   `json:"message"`
	} `json:"output"`
	Usage   json.RawMessage `json:"usage"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
}

type aliTaskListEnvelope struct {
	RequestID string            `json:"request_id"`
	Output    []aliTaskListItem `json:"output"`
	Total     int               `json:"total"`
	PageNum   int               `json:"page_num"`
	PageSize  int               `json:"page_size"`
	HasMore   bool              `json:"has_more"`
	Code      string            `json:"code"`
	Message   string            `json:"message"`
}

type aliTaskListItem struct {
	TaskID     string                 `json:"task_id"`
	TaskStatus string                 `json:"task_status"`
	Model      string                 `json:"model"`
	SubmitTime string                 `json:"submit_time"`
	Payload    map[string]interface{} `json:"payload"`
	Usage      json.RawMessage        `json:"usage"`
}

type aliSyncImageResponse struct {
	RequestID string          `json:"request_id"`
	Usage     json.RawMessage `json:"usage"`
	Output    struct {
		Choices []struct {
			Message struct {
				Content []struct {
					Image string `json:"image"`
					Text  string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	} `json:"output"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type aliPollingStream struct {
	adaptor             *AliAdaptor
	cfg                 *ProviderConfig
	taskID              string
	last                string
	usage               *dto.Usage
	initialUsagePending bool
	mediaStreamState
}

func (a *AliAdaptor) Chat(ctx context.Context, config *ProviderConfig, request *dto.MediaRequest) (*dto.MediaResponse, error) {
	cfg := aliCompatibleConfig(config)
	return (&OpenAIAdaptor{}).Chat(ctx, cfg, request)
}

func (a *AliAdaptor) Stream(ctx context.Context, config *ProviderConfig, request *dto.MediaRequest) (dto.TokenStream, error) {
	cfg := aliCompatibleConfig(config)
	return (&OpenAIAdaptor{}).Stream(ctx, cfg, request)
}

func (a *AliAdaptor) Media(ctx context.Context, config *ProviderConfig, request *dto.MediaRequest) (*dto.MediaResponse, error) {
	if request == nil {
		return nil, fmt.Errorf("ali request is required")
	}

	cfg := aliNativeConfig(config)

	switch request.Type {
	case dto.MediaTypeImage:
		endpoint, payload, async, err := a.buildImageRequest(request)
		if err != nil {
			return nil, err
		}
		if async {
			var out aliTaskCreateResponse
			headers := map[string]string{"X-DashScope-Async": "enable"}
			if err := a.doJSON(ctx, cfg, http.MethodPost, endpoint, payload, headers, &out); err != nil {
				return nil, err
			}
			return &dto.MediaResponse{
				RequestID: out.RequestID,
				Usage:     usageFromJSON(out.Usage),
				TaskID:    out.Output.TaskID,
				Status:    out.Output.TaskStatus,
				ErrorCode: firstNonEmptyString(out.Output.Code, out.Code),
				ErrorMessage: firstNonEmptyString(
					out.Output.Message,
					out.Message,
				),
			}, nil
		}

		var out aliSyncImageResponse
		if err := a.doJSON(ctx, cfg, http.MethodPost, endpoint, payload, nil, &out); err != nil {
			return nil, err
		}
		resp := &dto.MediaResponse{
			RequestID:    out.RequestID,
			Usage:        usageFromJSON(out.Usage),
			ErrorCode:    out.Code,
			ErrorMessage: out.Message,
		}
		for _, choice := range out.Output.Choices {
			for _, content := range choice.Message.Content {
				if content.Image != "" {
					resp.Data = append(resp.Data, dto.ImageData{URL: content.Image})
				}
				if resp.Text == "" && content.Text != "" {
					resp.Text = content.Text
				}
			}
		}
		if len(resp.Data) > 0 {
			resp.URL = resp.Data[0].URL
		}
		return resp, nil
	case dto.MediaTypeVideo:
		endpoint, payload, err := a.buildVideoRequest(request)
		if err != nil {
			return nil, err
		}
		var out aliTaskCreateResponse
		headers := map[string]string{"X-DashScope-Async": "enable"}
		if err := a.doJSON(ctx, cfg, http.MethodPost, endpoint, payload, headers, &out); err != nil {
			return nil, err
		}
		return &dto.MediaResponse{
			RequestID: out.RequestID,
			Usage:     usageFromJSON(out.Usage),
			TaskID:    out.Output.TaskID,
			Status:    out.Output.TaskStatus,
			ErrorCode: firstNonEmptyString(out.Output.Code, out.Code),
			ErrorMessage: firstNonEmptyString(
				out.Output.Message,
				out.Message,
			),
		}, nil
	default:
		return (&OpenAIAdaptor{}).Media(ctx, aliCompatibleConfig(config), request)
	}
}

func (a *AliAdaptor) TaskStatus(ctx context.Context, config *ProviderConfig, taskID string, _ ...map[string]string) (*dto.TaskStatusResponse, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("task id is required")
	}

	var out aliTaskStatusEnvelope
	if err := a.doJSON(ctx, aliNativeConfig(config), http.MethodGet, aliTaskEndpoint+url.PathEscape(taskID), nil, nil, &out); err != nil {
		return nil, err
	}

	resp := &dto.TaskStatusResponse{
		RequestID: out.RequestID,
		Usage:     taskUsage(usageFromJSON(out.Usage)),
		Output: dto.TaskStatusOutput{
			TaskID:        firstNonEmptyString(out.Output.TaskID, taskID),
			TaskStatus:    out.Output.TaskStatus,
			SubmitTime:    out.Output.SubmitTime,
			ScheduledTime: out.Output.ScheduledTime,
			EndTime:       out.Output.EndTime,
			URL:           firstNonEmptyString(out.Output.ResultURL, aliFirstResultURL(out.Output.Results)),
			VideoURL:      firstNonEmptyString(out.Output.VideoURL, aliFirstResultURL(out.Output.Results)),
			OrigPrompt:    out.Output.OrigPrompt,
			ActualPrompt:  out.Output.ActualPrompt,
			Code:          firstNonEmptyString(out.Output.Code, out.Code),
			Message: firstNonEmptyString(
				out.Output.Message,
				out.Message,
			),
		},
	}
	if resp.Output.URL == "" {
		resp.Output.URL = resp.Output.VideoURL
	}
	if resp.Output.VideoURL == "" {
		resp.Output.VideoURL = resp.Output.URL
	}
	return resp, nil
}

func (a *AliAdaptor) ListTasks(ctx context.Context, config *ProviderConfig, query map[string]string) (*dto.TaskListResponse, error) {
	var out aliTaskListEnvelope
	if err := a.doJSON(ctx, aliNativeConfig(config), http.MethodGet, aliTaskEndpoint+buildAliQuery(query), nil, nil, &out); err != nil {
		return nil, err
	}

	items := make([]dto.TaskListItem, 0, len(out.Output))
	for _, item := range out.Output {
		items = append(items, dto.TaskListItem{
			ID:        item.TaskID,
			TaskID:    item.TaskID,
			State:     item.TaskStatus,
			Model:     item.Model,
			CreatedAt: item.SubmitTime,
			Payload:   item.Payload,
			Usage:     taskUsage(usageFromJSON(item.Usage)),
		})
	}
	total := out.Total
	if total == 0 {
		total = len(items)
	}
	return &dto.TaskListResponse{
		Items:    items,
		Tasks:    items,
		Total:    total,
		PageNum:  out.PageNum,
		PageSize: out.PageSize,
		HasMore:  out.HasMore,
	}, nil
}

func (a *AliAdaptor) StreamMedia(ctx context.Context, config *ProviderConfig, request *dto.MediaRequest) (dto.TokenStream, error) {
	resp, err := a.Media(ctx, config, request)
	if err != nil {
		return nil, err
	}
	if resp.TaskID == "" {
		if resp.URL == "" {
			return nil, fmt.Errorf("ali did not return a task id or result url")
		}
		return &klingSingleTokenStream{
			token: &dto.StreamToken{
				Type:  "url",
				URL:   resp.URL,
				Text:  resp.Status,
				Usage: usagePointer(resp.Usage),
			},
		}, nil
	}
	return &aliPollingStream{adaptor: a, cfg: config, taskID: resp.TaskID, last: resp.Status, usage: usagePointer(resp.Usage), initialUsagePending: resp.Usage.HasUsage()}, nil
}

func (a *AliAdaptor) buildImageRequest(r *dto.MediaRequest) (string, map[string]interface{}, bool, error) {
	prompt := strings.TrimSpace(utils.MediaPromptWithSystem(r))
	if explicitPrompt := utils.GetStringExtra(r.Extra, "prompt"); explicitPrompt != "" {
		prompt = explicitPrompt
	}
	if prompt == "" {
		return "", nil, false, fmt.Errorf("ali image request requires a prompt")
	}

	mode := aliResolveImageMode(r)
	if mode == aliImageModeSync {
		payload := map[string]interface{}{
			"model": r.Model,
			"input": map[string]interface{}{
				"messages": []map[string]interface{}{
					{
						"role": "user",
						"content": []map[string]interface{}{
							{"text": prompt},
						},
					},
				},
			},
			"parameters": aliImageParameters(r),
		}
		return aliImageModeEndpoint[mode], payload, false, nil
	}

	parameters := aliImageParameters(r)
	if len(parameters) == 0 {
		parameters = nil
	}

	if mode == aliImageModeAsyncV2 {
		payload := map[string]interface{}{
			"model": r.Model,
			"input": map[string]interface{}{
				"messages": []map[string]interface{}{
					{
						"role": "user",
						"content": []map[string]interface{}{
							{"text": prompt},
						},
					},
				},
			},
		}
		if parameters != nil {
			payload["parameters"] = parameters
		}
		return aliImageModeEndpoint[mode], payload, true, nil
	}

	payload := map[string]interface{}{
		"model": r.Model,
		"input": map[string]interface{}{
			"prompt": prompt,
		},
	}
	if parameters != nil {
		payload["parameters"] = parameters
	}
	return aliImageModeEndpoint[mode], payload, true, nil
}

func (a *AliAdaptor) buildVideoRequest(r *dto.MediaRequest) (string, map[string]interface{}, error) {
	videoMode := aliResolveVideoMode(r)
	model := strings.TrimSpace(r.Model)
	if videoMode == aliVideoModeAnimate {
		return a.buildAnimateMixVideoRequest(r, model)
	}
	if videoMode == aliVideoModeAvatar || aliIsAvatarVideoModel(model) {
		return a.buildAvatarVideoRequest(r, model)
	}

	prompt := strings.TrimSpace(utils.MediaPromptWithSystem(r))
	input := map[string]interface{}{
		"prompt": prompt,
	}

	mediaProtocol := aliUsesMediaProtocol(model, r, videoMode)
	aliCopyInputExtras(input, r.Extra)
	if aliIsHappyWanModel(model) {
		delete(input, "audio_url")
	}
	media, err := aliVideoMedia(r, videoMode)
	if err != nil {
		return "", nil, err
	}
	if len(media) > 0 {
		input["media"] = media
	}
	if aliLegacyWanModel(model) {
		images := aliCollectImages(r)
		switch videoMode {
		case aliVideoModeImage:
			input["img_url"] = firstNonEmptyString(utils.GetStringExtra(r.Extra, "img_url"), firstAliImageURL(r))
		case aliVideoModeKeyframe:
			input["first_frame_url"] = firstNonEmptyString(utils.GetStringExtra(r.Extra, "first_frame_url"), firstAliImageURL(r))
			lastFrame := utils.GetStringExtra(r.Extra, "last_frame_url")
			if lastFrame == "" && len(images) > 1 {
				lastFrame = images[1]
			}
			if lastFrame != "" {
				input["last_frame_url"] = lastFrame
			}
		case aliVideoModeReference:
			references := utils.GetStringSliceExtra(r.Extra, "reference_urls")
			if len(references) == 0 {
				references = utils.GetStringSliceExtra(r.Extra, "reference_video_urls")
			}
			if len(references) == 0 {
				references = append(images, aliCollectVideos(r)...)
			}
			input["reference_urls"] = references
		}
	}

	payload := map[string]interface{}{
		"model": model,
		"input": input,
	}
	parameters := aliVideoParameters(r)
	if aliIsHappyWanModel(model) {
		if parameters == nil {
			parameters = map[string]interface{}{}
		}
		if _, ok := parameters["reference_task_type"]; !ok {
			switch videoMode {
			case aliVideoModeReference:
				parameters["reference_task_type"] = "reference"
			case aliVideoModeEdit:
				parameters["reference_task_type"] = "edit"
			case aliVideoModeExtend:
				parameters["reference_task_type"] = "extend"
			default:
				parameters["reference_task_type"] = "auto"
			}
		}
	}
	if len(parameters) > 0 {
		payload["parameters"] = parameters
	}

	endpoint := aliVideoModeEndpoint[videoMode]
	if mediaProtocol {
		endpoint = aliVideoEndpoint
	}
	if aliLegacyWanModel(model) && videoMode == aliVideoModeImage {
		endpoint = aliVideoEndpoint
	}
	if path := utils.GetStringExtra(r.Extra, "endpoint"); path != "" {
		endpoint = path
	}
	return endpoint, payload, nil
}

func (a *AliAdaptor) buildAnimateMixVideoRequest(r *dto.MediaRequest, model string) (string, map[string]interface{}, error) {
	input := map[string]interface{}{}
	if imageURL := firstNonEmptyString(utils.GetStringExtra(r.Extra, "image_url"), utils.GetStringExtra(r.Extra, "image"), firstAliImageURL(r)); imageURL != "" {
		input["image_url"] = imageURL
	}
	if videoURL := firstNonEmptyString(utils.GetStringExtra(r.Extra, "video_url"), utils.GetStringExtra(r.Extra, "video"), firstAliVideoURL(r)); videoURL != "" {
		input["video_url"] = videoURL
	}
	if watermark, ok := utils.GetBoolExtra(r.Extra, "watermark"); ok {
		input["watermark"] = watermark
	}

	parameters := map[string]interface{}{}
	mode := firstNonEmptyString(utils.GetStringExtra(r.Extra, "animate_mode"), utils.GetStringExtra(r.Extra, "service_mode"))
	if rawMode := utils.GetStringExtra(r.Extra, "mode"); rawMode == "wan-std" || rawMode == "wan-pro" {
		mode = rawMode
	}
	if mode == "" {
		mode = "wan-std"
	}
	parameters["mode"] = mode

	payload := map[string]interface{}{
		"model":      model,
		"input":      input,
		"parameters": parameters,
	}
	return aliEndpointOverride(r, aliImageToVideoEndpoint), payload, nil
}

func (a *AliAdaptor) buildAvatarVideoRequest(r *dto.MediaRequest, model string) (string, map[string]interface{}, error) {
	input := map[string]interface{}{}
	if imageURL := firstNonEmptyString(utils.GetStringExtra(r.Extra, "image_url"), utils.GetStringExtra(r.Extra, "image"), firstAliImageURL(r)); imageURL != "" {
		input["image_url"] = imageURL
	}
	if audioURL := firstNonEmptyString(utils.GetStringExtra(r.Extra, "audio_url"), utils.GetStringExtra(r.Extra, "audio")); audioURL != "" {
		input["audio_url"] = audioURL
	}

	parameters := map[string]interface{}{}
	if r.Resolution != "" {
		parameters["resolution"] = r.Resolution
	}
	for _, key := range []string{"resolution", "style"} {
		if value, ok := r.Extra[key]; ok && value != nil {
			parameters[key] = value
		}
	}

	payload := map[string]interface{}{
		"model": model,
		"input": input,
	}
	if len(parameters) > 0 {
		payload["parameters"] = parameters
	}
	return aliEndpointOverride(r, aliImageToVideoEndpoint), payload, nil
}

func (a *AliAdaptor) doJSON(ctx context.Context, cfg *ProviderConfig, method, path string, payload interface{}, extraHeaders map[string]string, out interface{}) error {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(aliBaseURL(cfg), "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	for key, value := range cfg.Headers {
		req.Header.Set(key, value)
	}
	for key, value := range extraHeaders {
		req.Header.Set(key, value)
	}

	client, err := providerHTTPClient(cfg)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr map[string]interface{}
		if err := json.Unmarshal(raw, &apiErr); err == nil {
			return fmt.Errorf("ali api error: status=%d code=%v message=%v request_id=%v", resp.StatusCode, apiErr["code"], apiErr["message"], apiErr["request_id"])
		}
		return fmt.Errorf("ali api error: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (w *aliPollingStream) Next(ctx context.Context) (*dto.StreamToken, error) {
	if err := w.streamError(ctx); err != nil {
		return nil, err
	}
	if w.initialUsagePending {
		w.initialUsagePending = false
		return &dto.StreamToken{Type: "usage", Usage: w.usage}, nil
	}
	for {
		status, err := w.adaptor.TaskStatus(ctx, w.cfg, w.taskID)
		if err != nil {
			return nil, err
		}
		state := status.Output.TaskStatus
		usageChanged := updateStreamUsage(&w.usage, streamUsage(status.Usage))
		if state == w.last && !aliTerminalTaskState(state) && !usageChanged {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
				continue
			}
		}
		w.last = state

		token := &dto.StreamToken{Type: "progress", Text: state, Usage: w.usage}
		switch {
		case aliTaskSucceeded(state):
			w.done.Store(true)
			token.Type = "url"
			token.URL = firstNonEmptyString(status.Output.VideoURL, status.Output.URL)
			return token, nil
		case aliTaskFailed(state):
			if status.Output.Message != "" {
				token.Text = status.Output.Message
			}
			return w.failWithUsage(token, fmt.Errorf("ali task failed: %s", token.Text))
		default:
			return token, nil
		}
	}
}

func aliCompatibleConfig(cfg *ProviderConfig) *ProviderConfig {
	cloned := aliCloneConfig(cfg)
	cloned.BaseURL = aliNormalizeCompatibleBaseURL(cloned.BaseURL)
	return cloned
}

func aliNativeConfig(cfg *ProviderConfig) *ProviderConfig {
	cloned := aliCloneConfig(cfg)
	cloned.BaseURL = aliNormalizeNativeBaseURL(cloned.BaseURL)
	return cloned
}

func aliCloneConfig(cfg *ProviderConfig) *ProviderConfig {
	if cfg == nil {
		return &ProviderConfig{BaseURL: aliNativeBaseURL}
	}
	cloned := *cfg
	if cfg.Headers != nil {
		cloned.Headers = copyMapString(cfg.Headers)
	}
	return &cloned
}

func copyMapString(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func aliNormalizeCompatibleBaseURL(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	switch trimmed {
	case "", aliNativeBaseURL:
		return aliCompatibleBaseURL
	default:
		if strings.HasSuffix(trimmed, "/compatible-mode/v1") {
			return trimmed
		}
		return trimmed + "/compatible-mode/v1"
	}
}

func aliNormalizeNativeBaseURL(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	switch trimmed {
	case "", aliCompatibleBaseURL:
		return aliNativeBaseURL
	default:
		if strings.HasSuffix(trimmed, "/compatible-mode/v1") {
			return strings.TrimSuffix(trimmed, "/compatible-mode/v1")
		}
		return trimmed
	}
}

func aliBaseURL(cfg *ProviderConfig) string {
	if cfg != nil && cfg.BaseURL != "" {
		return cfg.BaseURL
	}
	return aliNativeBaseURL
}

func aliImageParameters(r *dto.MediaRequest) (parameters map[string]interface{}) {
	parameters = make(map[string]interface{})
	if r.Size != "" {
		if aliIsAspectRatio(r.Size) {
			parameters["size"] = aliAspectRatioSize(r.Size)
		} else {
			parameters["size"] = r.Size
		}
	}
	if r.N > 0 {
		parameters["n"] = r.N
	}
	if r.Seed != 0 {
		parameters["seed"] = r.Seed
	}
	if r.ResponseFormat != "" {
		parameters["response_format"] = r.ResponseFormat
	}
	if len(parameters) == 0 {
		return nil
	}
	return parameters
}

func aliVideoParameters(r *dto.MediaRequest) (parameters map[string]interface{}) {
	parameters = map[string]interface{}{}
	if r.Size != "" {
		parameters["ratio"] = r.Size
	}
	if r.Duration != nil {
		parameters["duration"] = r.Duration
	}
	if r.Fps > 0 {
		parameters["fps"] = r.Fps
	}
	if r.Resolution != "" {
		parameters["resolution"] = r.Resolution
	}
	if r.Seed != 0 {
		parameters["seed"] = r.Seed
	}
	for _, key := range []string{
		"negative_prompt",
		"prompt_extend",
		"watermark",
		"shot_type",
		"audio",
		"template",
		"reference_task_type",
	} {
		if value, ok := r.Extra[key]; ok && value != nil {
			parameters[key] = value
		}
	}
	if len(parameters) == 0 {
		return nil
	}
	return parameters
}

func aliCollectImages(r *dto.MediaRequest) []string {
	out := make([]string, 0, len(r.Messages))
	for _, message := range r.Messages {
		if message.ImageURL != "" {
			out = append(out, message.ImageURL)
		}
	}
	out = append(out, utils.ParseExtraImageInputs(r.Extra)...)
	return compactStrings(out)
}

func aliCollectVideos(r *dto.MediaRequest) []string {
	out := make([]string, 0, len(r.Messages))
	for _, message := range r.Messages {
		if message.VideoURL != "" {
			out = append(out, message.VideoURL)
		}
	}
	if video := utils.GetStringExtra(r.Extra, "video"); video != "" {
		out = append(out, video)
	}
	out = append(out, utils.GetStringSliceExtra(r.Extra, "videos")...)
	return compactStrings(out)
}

func aliCollectAudio(r *dto.MediaRequest) []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, 2)
	for _, key := range []string{"audio_url", "audio", "reference_audio_url"} {
		if value := strings.TrimSpace(utils.GetStringExtra(r.Extra, key)); value != "" {
			out = append(out, value)
		}
	}
	out = append(out, utils.GetStringSliceExtra(r.Extra, "audios")...)
	return compactStrings(out)
}

const (
	aliModelFamilyUnknown            = ""
	aliModelFamilyQwenImage          = "qwen-image"
	aliModelFamilyWanImageGeneration = "wan-image-generation"
)

func aliMediaInput(r *dto.MediaRequest, videoMode string) []map[string]interface{} {
	if r == nil {
		return nil
	}
	if !aliUsesMediaProtocol(r.Model, r, videoMode) {
		return nil
	}
	files := aliMediaObjectsFromRequest(r)
	if len(files) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(files))
	firstFrameUsed := false
	happyWan := aliIsHappyWanModel(r.Model)
	happyHorse := aliIsHappyHorseModel(r.Model)
	for _, file := range files {
		urlValue, _ := file["url"].(string)
		urlValue = strings.TrimSpace(urlValue)
		if urlValue == "" {
			continue
		}
		typ, _ := file["type"].(string)
		typ = strings.ToLower(strings.TrimSpace(typ))
		mediaType := ""
		if happyWan {
			switch typ {
			case "first_frame", "last_frame", "reference_image", "reference_video", "reference_audio":
				mediaType = typ
			case "image":
				if videoMode == aliVideoModeReference || videoMode == aliVideoModeEdit || videoMode == aliVideoModeExtend {
					mediaType = "reference_image"
				} else if !firstFrameUsed {
					mediaType = "first_frame"
					firstFrameUsed = true
				} else {
					mediaType = "last_frame"
				}
			case "video":
				mediaType = "reference_video"
			case "audio":
				mediaType = "reference_audio"
			default:
				continue
			}
			item := copyMap(file)
			item["type"] = mediaType
			item["url"] = urlValue
			out = append(out, item)
			continue
		}
		if happyHorse {
			switch videoMode {
			case aliVideoModeImage, aliVideoModeKeyframe:
				switch typ {
				case "first_frame", "image":
					if firstFrameUsed {
						continue
					}
					mediaType = "first_frame"
					firstFrameUsed = true
				default:
					continue
				}
			case aliVideoModeReference:
				switch typ {
				case "reference_image", "image":
					mediaType = "reference_image"
				default:
					continue
				}
			default:
				continue
			}
			item := copyMap(file)
			item["type"] = mediaType
			item["url"] = urlValue
			out = append(out, item)
			continue
		}
		switch typ {
		case "reference_image", "reference_video", "first_frame", "last_frame", "first_clip":
			mediaType = typ
		case "image":
			if videoMode == aliVideoModeImage || videoMode == aliVideoModeKeyframe {
				if firstFrameUsed && videoMode == aliVideoModeKeyframe {
					mediaType = "last_frame"
				} else if firstFrameUsed && videoMode == aliVideoModeImage {
					mediaType = "last_frame"
				} else {
					mediaType = "first_frame"
					firstFrameUsed = true
				}
			} else {
				mediaType = "reference_image"
			}
		case "video":
			if videoMode == aliVideoModeImage || videoMode == aliVideoModeKeyframe {
				if firstFrameUsed {
					continue
				}
				mediaType = "first_clip"
				firstFrameUsed = true
			} else {
				mediaType = "reference_video"
			}
		default:
			continue
		}
		item := copyMap(file)
		item["type"] = mediaType
		item["url"] = urlValue
		out = append(out, item)
	}
	return out
}

// Explicit native media takes precedence over inferred image/video inputs.
func aliVideoMedia(r *dto.MediaRequest, mode string) ([]map[string]interface{}, error) {
	media := aliMediaInput(r, mode)
	raw, explicit := r.Extra["media"]
	audio := utils.GetStringExtra(r.Extra, "driving_audio")
	if aliIsHappyWanModel(r.Model) && audio == "" {
		audio = firstNonEmptyString(utils.GetStringExtra(r.Extra, "audio_url"), utils.GetStringExtra(r.Extra, "audio"), utils.GetStringExtra(r.Extra, "reference_audio_url"))
	}
	if !explicit && audio == "" {
		return media, nil
	}
	if !aliUsesMediaProtocol(r.Model, r, mode) {
		return nil, fmt.Errorf("ali media/driving_audio requires a model and mode using the native media protocol")
	}
	if explicit {
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, fmt.Errorf("ali media: %w", err)
		}
		if err := json.Unmarshal(data, &media); err != nil || len(media) == 0 {
			return nil, fmt.Errorf("ali media must be a nonempty array of objects")
		}
	}
	hasAudio := false
	for i, item := range media {
		if utils.GetStringExtra(item, "type") == "" || utils.GetStringExtra(item, "url") == "" {
			return nil, fmt.Errorf("ali media[%d] requires type and url", i)
		}
		hasAudio = hasAudio || item["type"] == "driving_audio" || (aliIsHappyWanModel(r.Model) && item["type"] == "reference_audio")
	}
	if audio != "" && !hasAudio {
		mediaType := "driving_audio"
		if aliIsHappyWanModel(r.Model) {
			mediaType = "reference_audio"
		}
		media = append(media, map[string]interface{}{"type": mediaType, "url": audio})
	}
	return media, nil
}

func aliMediaObjectsFromRequest(r *dto.MediaRequest) []map[string]interface{} {
	files := aliMediaObjectsFromImages(aliCollectImages(r))
	for _, video := range aliCollectVideos(r) {
		if urlValue := strings.TrimSpace(video); urlValue != "" {
			files = append(files, map[string]interface{}{"type": "video", "url": urlValue})
		}
	}
	if aliIsHappyWanModel(r.Model) {
		for _, audio := range aliCollectAudio(r) {
			files = append(files, map[string]interface{}{"type": "audio", "url": audio})
		}
	}
	return files
}

func aliMediaObjectsFromImages(images []string) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(images))
	for _, image := range images {
		if urlValue := strings.TrimSpace(image); urlValue != "" {
			out = append(out, map[string]interface{}{"type": "image", "url": urlValue})
		}
	}
	return out
}

func aliIsAspectRatio(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || !strings.Contains(value, ":") {
		return false
	}
	parts := strings.Split(value, ":")
	return len(parts) == 2 && strings.TrimSpace(parts[0]) != "" && strings.TrimSpace(parts[1]) != ""
}

func aliAspectRatioSize(value string) string {
	switch strings.TrimSpace(value) {
	case "16:9":
		return "1696*960"
	case "9:16":
		return "960*1696"
	case "1:1":
		return "1280*1280"
	case "4:3":
		return "1472*1104"
	case "3:4":
		return "1104*1472"
	default:
		return value
	}
}

func aliModelFamily(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(model, "qwen-image"):
		return aliModelFamilyQwenImage
	case strings.Contains(model, "t2i"), strings.Contains(model, "text2image"):
		return aliModelFamilyWanImageGeneration
	default:
		return aliModelFamilyUnknown
	}
}

func aliResolveImageMode(r *dto.MediaRequest) string {
	if async, ok := utils.GetBoolExtra(r.Extra, "async"); ok && !async {
		return aliImageModeSync
	}
	if mode := normalizeAliImageMode(utils.GetStringExtra(r.Extra, "mode")); mode != "" {
		return mode
	}
	if mode := normalizeAliImageMode(r.Model); mode != "" {
		return mode
	}
	switch aliModelFamily(r.Model) {
	case aliModelFamilyQwenImage:
		return aliImageModeSync
	case aliModelFamilyWanImageGeneration:
		return aliImageModeAsyncV2
	default:
		return aliImageModeAsyncV1
	}
}

func normalizeAliImageMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "sync", "multimodal-generation", "qwen-image":
		return aliImageModeSync
	case "image-generation", "async-v2", "wan-t2i":
		return aliImageModeAsyncV2
	case "text2image", "image-synthesis", "async-v1":
		return aliImageModeAsyncV1
	default:
		switch {
		case strings.Contains(mode, "qwen-image"):
			return aliImageModeSync
		// wanx2.1 t2i still uses old text2image endpoint.
		case strings.Contains(mode, "wanx2.1") && (strings.Contains(mode, "t2i") || strings.Contains(mode, "text2image")):
			return aliImageModeAsyncV1
		case strings.Contains(mode, "t2i"), strings.Contains(mode, "text2image"):
			return aliImageModeAsyncV2
		}
		return ""
	}
}

func aliResolveVideoMode(r *dto.MediaRequest) string {
	if mode := normalizeAliVideoMode(utils.GetStringExtra(r.Extra, "mode")); mode != "" {
		return mode
	}
	if aliIsHappyWanModel(r.Model) {
		if mode := normalizeAliVideoMode(utils.GetStringExtra(r.Extra, "reference_task_type")); mode != "" {
			return mode
		}
	}
	if mode := normalizeAliVideoMode(r.Model); mode != "" {
		return mode
	}
	return aliVideoModeText
}

func normalizeAliVideoMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return ""
	}
	switch {
	case strings.Contains(mode, "animate"), strings.Contains(mode, "换人"), strings.Contains(mode, "replace-person"), strings.Contains(mode, "video-replace"):
		return aliVideoModeAnimate
	case strings.Contains(mode, "s2v"), strings.Contains(mode, "avatar"), strings.Contains(mode, "数字人"):
		return aliVideoModeAvatar
	case strings.Contains(mode, "r2v"), strings.Contains(mode, "reference"):
		return aliVideoModeReference
	case strings.Contains(mode, "extend"):
		return aliVideoModeExtend
	case strings.Contains(mode, "edit"):
		return aliVideoModeEdit
	case strings.Contains(mode, "kf2v"), strings.Contains(mode, "keyframe"):
		return aliVideoModeKeyframe
	case strings.Contains(mode, "i2v"), strings.Contains(mode, "img2video"), strings.Contains(mode, "image2video"):
		return aliVideoModeImage
	default:
		if strings.Contains(mode, "t2v") || strings.Contains(mode, "text-to-video") || strings.Contains(mode, "video-generation") {
			return aliVideoModeText
		}
		return ""
	}
}

func aliIsAvatarVideoModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(model, "s2v") || strings.Contains(model, "avatar")
}

func aliCopyInputExtras(input, extra map[string]interface{}) {
	for _, key := range []string{"negative_prompt", "audio_url", "reference_voice"} {
		if value, ok := extra[key]; ok && value != nil {
			input[key] = value
		}
	}
}

func aliUsesMediaProtocol(model string, r *dto.MediaRequest, videoMode string) bool {
	if aliLegacyWanModel(model) {
		return false
	}
	if aliIsHappyWanModel(model) {
		return true
	}
	if !aliIsWanModel(model) && !aliIsHappyHorseModel(model) {
		return false
	}
	switch videoMode {
	case aliVideoModeImage, aliVideoModeKeyframe, aliVideoModeReference:
		return true
	default:
		return false
	}
}

func aliLegacyWanModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	for _, prefix := range []string{"wanx2.1-", "wan2.2-", "wan2.5-", "wan2.6-"} {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

func aliIsWanModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "wan") || strings.Contains(model, "/wan")
}

func aliIsHappyHorseModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "happyhorse") || strings.Contains(model, "/happyhorse")
}

func aliIsHappyWanModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "happywan") || strings.Contains(model, "/happywan")
}

func aliEndpointOverride(r *dto.MediaRequest, fallback string) string {
	if path := utils.GetStringExtra(r.Extra, "endpoint"); path != "" {
		return path
	}
	return fallback
}

func firstAliImageURL(r *dto.MediaRequest) string {
	if r == nil {
		return ""
	}
	if images := aliCollectImages(r); len(images) > 0 {
		return images[0]
	}
	return ""
}

func firstAliVideoURL(r *dto.MediaRequest) string {
	if r == nil {
		return ""
	}
	if videos := aliCollectVideos(r); len(videos) > 0 {
		return videos[0]
	}
	return ""
}

func aliFirstResultURL(results []map[string]interface{}) string {
	for _, result := range results {
		for _, key := range []string{"url", "video_url", "image_url"} {
			if value, ok := result[key].(string); ok && value != "" {
				return value
			}
		}
	}
	return ""
}

func aliTaskSucceeded(state string) bool {
	state = strings.ToUpper(strings.TrimSpace(state))
	return state == "SUCCEEDED" || state == "SUSPENDED"
}

func aliTaskFailed(state string) bool {
	state = strings.ToUpper(strings.TrimSpace(state))
	return state == "FAILED" || state == "CANCELED"
}

func aliTerminalTaskState(state string) bool {
	return aliTaskSucceeded(state) || aliTaskFailed(state)
}

func buildAliQuery(query map[string]string) string {
	if len(query) == 0 {
		return ""
	}
	values := url.Values{}
	for key, value := range query {
		if strings.TrimSpace(key) == "" || value == "" {
			continue
		}
		values.Set(key, value)
	}
	encoded := values.Encode()
	if encoded == "" {
		return ""
	}
	return "?" + encoded
}
