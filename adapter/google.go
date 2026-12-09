// Package adapter provides Google Gemini adaptor implementation using the new official genai SDK.
package adapter

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/YspCoder/omnigo/dto"
	"github.com/YspCoder/omnigo/utils"
	"google.golang.org/genai"
)

type GoogleAdaptor struct {
	client      *genai.Client
	clientMutex sync.Mutex
}

func (a *GoogleAdaptor) getClient(ctx context.Context, cfg *ProviderConfig) (*genai.Client, error) {
	a.clientMutex.Lock()
	defer a.clientMutex.Unlock()
	if a.client != nil {
		return a.client, nil
	}
	cc := &genai.ClientConfig{
		APIKey:      cfg.APIKey,
		Backend:     genai.BackendGeminiAPI,
		HTTPOptions: genai.HTTPOptions{APIVersion: "v1beta"},
	}
	httpClient, err := providerHTTPClient(cfg)
	if err != nil {
		return nil, err
	}
	cc.HTTPClient = httpClient
	cc.HTTPOptions.Headers = make(http.Header, len(cfg.Headers))
	for key, value := range cfg.Headers {
		cc.HTTPOptions.Headers.Set(key, value)
	}
	if baseURL := strings.TrimSpace(cfg.BaseURL); baseURL != "" {
		cc.HTTPOptions.BaseURL = baseURL
	}
	c, err := genai.NewClient(ctx, cc)
	if err != nil {
		return nil, err
	}
	a.client = c
	return c, nil
}

func (a *GoogleAdaptor) Chat(ctx context.Context, cfg *ProviderConfig, r *dto.MediaRequest) (*dto.MediaResponse, error) {
	if googleUsesInteractions(cfg, r) {
		return a.interaction(ctx, cfg, r)
	}
	c, err := a.getClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	contents, err := a.toContents(ctx, c, r)
	if err != nil {
		return nil, err
	}
	config, err := a.toGenCfg(r)
	if err != nil {
		return nil, err
	}
	resp, err := c.Models.GenerateContent(ctx, r.Model, contents, config)
	if err != nil {
		return nil, err
	}
	return googleContentResponse(resp), nil
}

func (a *GoogleAdaptor) Stream(ctx context.Context, cfg *ProviderConfig, r *dto.MediaRequest) (dto.TokenStream, error) {
	if googleUsesInteractions(cfg, r) {
		return a.interactionStream(ctx, cfg, r)
	}
	c, err := a.getClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	contents, err := a.toContents(ctx, c, r)
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	config, err := a.toGenCfg(r)
	if err != nil {
		cancel()
		return nil, err
	}
	seq := c.Models.GenerateContentStream(streamCtx, r.Model, contents, config)
	next, stop := iter.Pull2(seq)
	return newCancellableStream(&googleStream{next: next, stop: stop}, cancel), nil
}

func (a *GoogleAdaptor) Media(ctx context.Context, cfg *ProviderConfig, r *dto.MediaRequest) (*dto.MediaResponse, error) {
	if googleUsesInteractions(cfg, r) {
		return a.interaction(ctx, cfg, r)
	}
	c, err := a.getClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	switch r.Type {
	case dto.MediaTypeImage:
		model := normalizeGoogleMediaModel(r.Model)
		if isGoogleGenerateContentImageModel(model) {
			contents, err := a.toMediaPromptContents(ctx, c, r)
			if err != nil {
				return nil, err
			}
			config, err := a.toImgContentCfg(r)
			if err != nil {
				return nil, err
			}
			resp, err := c.Models.GenerateContent(ctx, model, contents, config)
			if err != nil {
				return nil, err
			}
			return googleContentResponse(resp), nil
		}
		return googleImagen(ctx, c, r)
	case dto.MediaTypeVideo:
		op, err := googleVeo(ctx, c, r)
		if err != nil {
			return nil, err
		}
		return a.toVidResp(ctx, op)
	default:
		return nil, fmt.Errorf("unsupported media type for Google: %s", r.Type)
	}
}

func (a *GoogleAdaptor) TaskStatus(ctx context.Context, config *ProviderConfig, id string, _ ...map[string]string) (*dto.TaskStatusResponse, error) {
	if googleUsesInteractions(config, nil) || strings.HasPrefix(id, "interactions/") {
		return a.interactionStatus(ctx, config, id)
	}
	c, err := a.getClient(ctx, config)
	if err != nil {
		return nil, err
	}
	op, err := c.Operations.GetVideosOperation(ctx, &genai.GenerateVideosOperation{Name: id}, nil)
	if err != nil {
		return nil, err
	}

	status := "RUNNING"
	videoURL := ""
	videoB64JSON := ""
	videoMIMEType := ""
	code := ""
	message := ""
	if op.Done {
		if len(op.Error) > 0 {
			status = "FAILED"
			code, message = mapErr(op.Error)
		} else {
			status = "SUCCEEDED"
			videoURL, videoB64JSON, videoMIMEType, err = a.googleVideoPayload(ctx, c, op.Response)
			if err != nil {
				return nil, err
			}
		}
	}

	return &dto.TaskStatusResponse{
		Output: dto.TaskStatusOutput{
			TaskID:        op.Name,
			TaskStatus:    status,
			VideoURL:      videoURL,
			VideoB64JSON:  videoB64JSON,
			VideoMIMEType: videoMIMEType,
			Code:          code,
			Message:       message,
		},
	}, nil
}

func (a *GoogleAdaptor) ListTasks(ctx context.Context, config *ProviderConfig, query map[string]string) (*dto.TaskListResponse, error) {
	return nil, fmt.Errorf("task list not supported by Google adaptor")
}

// Helpers
func (a *GoogleAdaptor) toContents(ctx context.Context, c *genai.Client, r *dto.MediaRequest) ([]*genai.Content, error) {
	messages := utils.NonSystemMessages(r.Messages)
	lastUserIdx := lastGoogleUserMessageIndex(messages)
	res := make([]*genai.Content, 0, len(messages))
	names := make(map[string]string)
	for idx, m := range messages {
		parts, err := googleFunctionParts(m, names)
		if err != nil {
			return nil, err
		}
		if m.Role != "tool" {
			content, err := googleMessageParts(ctx, googleHTTPClient(c), m, idx == lastUserIdx, r)
			if err != nil {
				return nil, err
			}
			parts = append(content, parts...)
		}
		if len(parts) == 0 {
			continue
		}
		role := m.Role
		if role == "assistant" {
			role = genai.RoleModel
		} else if role == "tool" {
			role = genai.RoleUser
		}
		res = append(res, &genai.Content{Role: role, Parts: parts})
	}
	return res, nil
}

func (a *GoogleAdaptor) toMediaPromptContents(ctx context.Context, c *genai.Client, r *dto.MediaRequest) ([]*genai.Content, error) {
	var parts []*genai.Part
	prompt := strings.TrimSpace(r.Prompt)
	if prompt == "" {
		var texts []string
		for _, message := range r.Messages {
			if text, ok := messageContentText(message.Content); message.Role == "user" && ok && strings.TrimSpace(text) != "" {
				texts = append(texts, text)
			}
		}
		prompt = strings.Join(texts, "\n\n")
	}
	if prompt = googleImageCountPrompt(prompt, r); prompt != "" {
		parts = append(parts, genai.NewPartFromText(prompt))
	}
	inputs, err := googleImageReferences(googleAllImageInputs(r), r.Extra["mask"])
	if err != nil {
		return nil, err
	}
	for _, input := range inputs {
		part, err := googleImagePartFromInput(ctx, googleHTTPClient(c), input.url)
		if err != nil {
			return nil, err
		}
		if input.role != "" {
			part.ImageMetadata = &genai.ImageMetadata{ReferenceType: input.role}
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return []*genai.Content{{Role: genai.RoleUser, Parts: parts}}, nil
}

// Gemini returns multiple images as parts of one candidate. The count is
// requested in the prompt; UPSCALE and SVG_LAYERING define their own outputs.
func googleImageCountPrompt(prompt string, r *dto.MediaRequest) string {
	if r.Type == dto.MediaTypeImage && r.N > 1 && utils.GetStringExtra(r.Extra, "image_task") == "" {
		return strings.TrimSpace(fmt.Sprintf("%s\n\nReturn %d separate images in this response.", prompt, r.N))
	}
	return prompt
}

func (a *GoogleAdaptor) toGenCfg(r *dto.MediaRequest) (*genai.GenerateContentConfig, error) {
	cfg := &genai.GenerateContentConfig{}
	if systemPrompt := utils.FirstSystemMessage(r.Messages); systemPrompt != "" {
		cfg.SystemInstruction = &genai.Content{
			Role:  "system",
			Parts: []*genai.Part{genai.NewPartFromText(systemPrompt)},
		}
	}
	if temperature, ok := requestTemperature(r); ok {
		cfg.Temperature = genai.Ptr(float32(temperature))
	}
	if r.MaxTokens != 0 {
		cfg.MaxOutputTokens = int32(r.MaxTokens)
	}
	return cfg, googleApplyTools(cfg, r)
}

func (a *GoogleAdaptor) toImgContentCfg(r *dto.MediaRequest) (*genai.GenerateContentConfig, error) {
	cfg, err := a.toGenCfg(r)
	if err != nil {
		return nil, err
	}
	cfg.ResponseModalities = []string{"TEXT", "IMAGE"}
	cfg.ImageConfig, err = googleImageConfig(r)
	if err != nil {
		return nil, err
	}
	if cfg.ImageConfig.Task == genai.ImageTaskUpscale {
		cfg.ResponseModalities = []string{"IMAGE"}
	}
	if level := utils.GetStringExtra(r.Extra, "thinking_level"); level != "" {
		cfg.ThinkingConfig = &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevel(strings.ToUpper(level))}
	}
	if types := googleImageSearch(r); types != nil {
		cfg.Tools = append(cfg.Tools, &genai.Tool{GoogleSearch: &genai.GoogleSearch{SearchTypes: types}})
	}
	return cfg, nil
}

var googlePixelSize = regexp.MustCompile(`^[1-9][0-9]*[xX][1-9][0-9]*$`)

func googleImageConfig(r *dto.MediaRequest) (*genai.ImageConfig, error) {
	ratio, size := normalizeGoogleImageShape(r.Size, r.Resolution)
	values := [2]string{r.Size, r.Resolution}
	for i, value := range values {
		value = strings.TrimSpace(value)
		switch {
		case strings.EqualFold(value, "8K"):
			size = "8K"
		case strings.ContainsAny(value, "xX"):
			if !googlePixelSize.MatchString(value) {
				return nil, fmt.Errorf("invalid google pixel dimensions %q, expected WIDTHxHEIGHT", value)
			}
			if strings.TrimSpace(values[1-i]) != "" {
				return nil, fmt.Errorf("google custom pixel dimensions cannot be combined with another size or aspect ratio")
			}
			size = strings.ToLower(value)
		}
	}
	return &genai.ImageConfig{
		AspectRatio: ratio, ImageSize: size,
		Background:       genai.Background(strings.ToUpper(utils.GetStringExtra(r.Extra, "image_background"))),
		Task:             genai.ImageTask(strings.ToUpper(utils.GetStringExtra(r.Extra, "image_task"))),
		PersonGeneration: utils.GetStringExtra(r.Extra, "person_generation"),
	}, nil
}

func googleImageSearch(r *dto.MediaRequest) *genai.SearchTypes {
	web, _ := utils.GetBoolExtra(r.Extra, "web_search")
	image, _ := utils.GetBoolExtra(r.Extra, "image_search")
	if !web && !image {
		return nil
	}
	types := &genai.SearchTypes{}
	if web {
		types.WebSearch = &genai.WebSearch{}
	}
	if image {
		types.ImageSearch = &genai.ImageSearch{}
	}
	return types
}

type googleImageReference struct {
	url  string
	role genai.ImageReferenceType
}

func googleImageReferences(images []string, mask any) ([]googleImageReference, error) {
	refs := make([]googleImageReference, 0, len(images)+1)
	for _, image := range images {
		refs = append(refs, googleImageReference{url: image})
	}
	if mask != nil {
		masks := utils.ContentImageURLs(mask)
		if len(images) == 0 || len(masks) != 1 || strings.TrimSpace(masks[0]) == "" {
			return nil, fmt.Errorf("google masked editing requires a base image and one PNG mask")
		}
		refs[0].role = genai.ImageReferenceTypeBaseImage
		refs = append(refs, googleImageReference{url: masks[0], role: genai.ImageReferenceTypeMask})
	}
	return refs, nil
}

func (a *GoogleAdaptor) toVidResp(ctx context.Context, op *genai.GenerateVideosOperation) (*dto.MediaResponse, error) {
	res := &dto.MediaResponse{
		TaskID: op.Name,
	}
	if !op.Done {
		res.Status = "RUNNING"
		return res, nil
	}
	if len(op.Error) > 0 {
		res.Status = "FAILED"
		res.ErrorCode, res.ErrorMessage = mapErr(op.Error)
		return res, nil
	}
	res.Status = "SUCCEEDED"
	var err error
	res.Video.URL, res.Video.B64JSON, res.Video.MIMEType, err = a.googleVideoPayload(ctx, a.client, op.Response)
	if err != nil {
		return nil, err
	}
	res.URL = res.Video.URL
	return res, nil
}

func firstGeneratedVideo(resp *genai.GenerateVideosResponse) *genai.GeneratedVideo {
	if resp == nil || len(resp.GeneratedVideos) == 0 {
		return nil
	}
	v := resp.GeneratedVideos[0]
	if v == nil || v.Video == nil {
		return nil
	}
	return v
}

func (a *GoogleAdaptor) googleVideoPayload(ctx context.Context, c *genai.Client, resp *genai.GenerateVideosResponse) (url, b64JSON, mimeType string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", "", err
	}
	v := firstGeneratedVideo(resp)
	if v == nil || v.Video == nil {
		return "", "", "", nil
	}

	url = v.Video.URI
	mimeType = v.Video.MIMEType
	if mimeType == "" {
		mimeType = "video/mp4"
	}

	videoBytes := v.Video.VideoBytes
	if len(videoBytes) == 0 && c != nil && c.ClientConfig().Backend != genai.BackendVertexAI {
		data, err := googleDownloadVideo(ctx, c, v.Video.URI)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", "", ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", "", "", err
		}
		if err == nil {
			videoBytes = data
		}
	}
	if len(videoBytes) > 0 {
		b64JSON = base64.StdEncoding.EncodeToString(videoBytes)
	}
	return url, b64JSON, mimeType, nil
}

// googleDownloadVideo keeps SDK URL/auth handling while checking and closing
// the HTTP response, which Files.Download does not do in the current SDK.
func googleDownloadVideo(ctx context.Context, client *genai.Client, uri string) ([]byte, error) {
	config := client.ClientConfig()
	config.HTTPOptions.Headers = config.HTTPOptions.Headers.Clone()
	httpClient := *googleHTTPClient(client)
	transport := &googleDownloadTransport{RoundTripper: httpClient.Transport}
	if transport.RoundTripper == nil {
		transport.RoundTripper = http.DefaultTransport
	}
	httpClient.Transport = transport
	config.HTTPClient = &httpClient
	downloadClient, err := genai.NewClient(ctx, &config)
	if err != nil {
		return nil, err
	}
	// Use a private Video because the SDK stores downloaded bytes in it before
	// returning; a failed download must not cache an error body as video data.
	data, err := downloadClient.Files.Download(ctx, genai.NewDownloadURIFromVideo(&genai.Video{URI: uri}), nil)
	if response := transport.response; response != nil {
		if response.Body != nil {
			response.Body.Close()
		}
		if err == nil && (response.StatusCode < 200 || response.StatusCode >= 300) {
			return nil, fmt.Errorf("google video download: HTTP status %d", response.StatusCode)
		}
	}
	return data, err
}

type googleDownloadTransport struct {
	http.RoundTripper
	response *http.Response
}

func (t *googleDownloadTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.RoundTripper.RoundTrip(request)
	t.response = response
	return response, err
}

func mapErr(errMap map[string]any) (code, message string) {
	if v, ok := errMap["code"]; ok {
		code = fmt.Sprint(v)
	}
	if v, ok := errMap["message"]; ok {
		message = fmt.Sprint(v)
	}
	return code, message
}

func normalizeGoogleMediaModel(model string) string {
	return strings.TrimSpace(model)
}

func isGoogleGenerateContentImageModel(model string) bool {
	model = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(model)), "models/")
	if model == "" {
		return false
	}
	if strings.HasPrefix(model, "imagen-") {
		return false
	}
	return strings.HasPrefix(model, "gemini-nano-banana-") || strings.Contains(model, "image")
}

func googleMessageParts(ctx context.Context, httpClient *http.Client, m dto.Message, includeExtraImages bool, r *dto.MediaRequest) ([]*genai.Part, error) {
	parts := make([]*genai.Part, 0, 1+len(googleMessageImageInputs(m))+len(googleExtraImageInputs(r)))
	if text, ok := messageContentText(m.Content); ok && strings.TrimSpace(text) != "" {
		parts = append(parts, genai.NewPartFromText(text))
	}
	imageParts, err := googleImagePartsFromInputs(ctx, httpClient, googleMessageImageInputs(m))
	if err != nil {
		return nil, err
	}
	parts = append(parts, imageParts...)
	if includeExtraImages {
		extraParts, err := googleImagePartsFromInputs(ctx, httpClient, googleExtraImageInputs(r))
		if err != nil {
			return nil, err
		}
		parts = append(parts, extraParts...)
	}
	return parts, nil
}

func lastGoogleUserMessageIndex(messages []dto.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == genai.RoleUser || messages[i].Role == "user" {
			return i
		}
	}
	return -1
}

func googleImagePartsFromInputs(ctx context.Context, httpClient *http.Client, inputs []string) ([]*genai.Part, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	parts := make([]*genai.Part, 0, len(inputs))
	for _, raw := range inputs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		part, err := googleImagePartFromInput(ctx, httpClient, raw)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func googleImagePartFromInput(ctx context.Context, httpClient *http.Client, raw string) (*genai.Part, error) {
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		mimeType, data, err := decodeDataURL(raw)
		if err != nil {
			return nil, err
		}
		if mimeType == "" {
			mimeType = googleImageMIMEType(raw)
		}
		return genai.NewPartFromBytes(data, mimeType), nil
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid image input %q: %w", raw, err)
	}
	if parsed.Scheme == "http" || parsed.Scheme == "https" {
		data, mimeType, err := googleFetchImageBytes(ctx, httpClient, raw)
		if err != nil {
			return nil, err
		}
		return genai.NewPartFromBytes(data, mimeType), nil
	}

	return genai.NewPartFromURI(raw, googleImageMIMEType(raw)), nil
}

func googleHTTPClient(c *genai.Client) *http.Client {
	if c != nil {
		cfg := c.ClientConfig()
		if cfg.HTTPClient != nil {
			return cfg.HTTPClient
		}
	}
	return http.DefaultClient
}

func googleFetchImageBytes(ctx context.Context, httpClient *http.Client, raw string) ([]byte, string, error) {
	const maxImageBytes = 50 << 20
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", fmt.Errorf("build image request %q: %w", raw, err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("download image %q: %w", raw, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("download image %q: unexpected status %s", raw, resp.Status)
	}
	if resp.ContentLength > maxImageBytes {
		return nil, "", fmt.Errorf("download image %q exceeds 50MB", raw)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read image %q: %w", raw, err)
	}
	if len(data) > maxImageBytes {
		return nil, "", fmt.Errorf("download image %q exceeds 50MB", raw)
	}
	mimeType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if idx := strings.Index(mimeType, ";"); idx >= 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	if mimeType == "" {
		mimeType = googleImageMIMEType(raw)
	}
	return data, mimeType, nil
}

func decodeDataURL(raw string) (string, []byte, error) {
	comma := strings.IndexByte(raw, ',')
	if comma <= 5 {
		return "", nil, fmt.Errorf("invalid data url")
	}
	header := raw[5:comma]
	body := raw[comma+1:]
	mimeType := ""
	isBase64 := false
	for _, part := range strings.Split(header, ";") {
		part = strings.TrimSpace(part)
		switch {
		case part == "":
		case part == "base64":
			isBase64 = true
		case mimeType == "":
			mimeType = part
		}
	}
	if !isBase64 {
		decoded, err := url.QueryUnescape(body)
		if err != nil {
			return "", nil, fmt.Errorf("decode data url: %w", err)
		}
		return mimeType, []byte(decoded), nil
	}
	data, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", nil, fmt.Errorf("decode base64 data url: %w", err)
	}
	return mimeType, data, nil
}

func googleAllImageInputs(r *dto.MediaRequest) []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.Messages)+4)
	for _, msg := range r.Messages {
		out = append(out, googleMessageImageInputs(msg)...)
	}
	out = append(out, googleExtraImageInputs(r)...)
	return compactGoogleImageInputs(out)
}

func googleMessageImageInputs(msg dto.Message) []string {
	images := compactGoogleImageInputs([]string{msg.ImageURL})
	switch msg.Content.(type) {
	case []any, []map[string]any, map[string]any:
		for _, part := range arkContentPartsFromValue(msg.Content) {
			if part.ImageURL != nil {
				images = append(images, part.ImageURL.URL)
			}
		}
	}
	return images
}

func googleExtraImageInputs(r *dto.MediaRequest) []string {
	if r == nil {
		return nil
	}
	return compactGoogleImageInputs(utils.ParseExtraImageInputs(r.Extra))
}

func compactGoogleImageInputs(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func googleImageMIMEType(raw string) string {
	if parsed, err := url.Parse(raw); err == nil {
		raw = parsed.Path
	}
	switch strings.ToLower(filepath.Ext(raw)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	default:
		return "image/png"
	}
}

func normalizeGoogleImageShape(size, resolution string) (aspectRatio, imageSize string) {
	for _, value := range []string{size, resolution} {
		v := strings.TrimSpace(value)
		if v == "" {
			continue
		}
		switch {
		case isGoogleImageAspectRatio(v):
			aspectRatio = v
		case isGoogleImageSize(v):
			imageSize = strings.ToUpper(v)
		}
	}
	return aspectRatio, imageSize
}

func isGoogleImageAspectRatio(value string) bool {
	switch strings.TrimSpace(value) {
	case "1:1", "1:4", "4:1", "1:8", "8:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9":
		return true
	default:
		return false
	}
}

func isGoogleImageSize(value string) bool {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "512", "1K", "2K", "4K":
		return true
	default:
		return false
	}
}

func googleContentResponse(resp *genai.GenerateContentResponse) *dto.MediaResponse {
	res := &dto.MediaResponse{}
	if resp == nil {
		return res
	}

	res.ID, res.Model = resp.ResponseID, resp.ModelVersion
	res.Usage = googleContentUsage(resp.UsageMetadata)
	var order []map[string]any
	metadata := map[string]any{}
	grounding := map[int]*genai.GroundingMetadata{}
	for _, cand := range resp.Candidates {
		if cand == nil {
			continue
		}
		choice := dto.ChatChoice{Index: int(cand.Index), Message: dto.Message{Role: "assistant"}, FinishReason: string(cand.FinishReason)}
		var text strings.Builder
		if cand.GroundingMetadata != nil {
			grounding[choice.Index] = cand.GroundingMetadata
		}
		for part := range googleVisibleParts(cand) {
			if part.Text != "" {
				text.WriteString(part.Text)
				order = append(order, map[string]any{"candidate_index": choice.Index, "text": part.Text})
			}
			if part.FunctionCall != nil {
				choice.Message.ToolCalls = append(choice.Message.ToolCalls, googleToolCall(part, choice.Index, len(choice.Message.ToolCalls)))
			}
			if image, ok := googlePartImage(part); ok {
				order = append(order, map[string]any{"candidate_index": choice.Index, "image_index": len(res.Data)})
				res.Data = append(res.Data, image)
			}
		}
		choice.Message.Content = text.String()
		if len(choice.Message.ToolCalls) > 0 {
			choice.FinishReason = "tool_calls"
		}
		res.Choices = append(res.Choices, choice)
	}
	if len(res.Choices) > 0 {
		res.Text, _ = res.Choices[0].Message.Content.(string)
	}
	if len(res.Data) > 0 {
		res.URL = res.Data[0].URL
		metadata["content_parts"] = order
	}
	if len(grounding) > 0 {
		metadata["grounding_metadata"] = grounding
	}
	if len(metadata) > 0 {
		res.Metadata = metadata
	}
	return res
}

func googleContentUsage(usage *genai.GenerateContentResponseUsageMetadata) dto.Usage {
	if usage == nil {
		return dto.Usage{}
	}
	result := usageFromValue(usage)
	result.PromptTokens = int(usage.PromptTokenCount + usage.ToolUsePromptTokenCount)
	result.CompletionTokens = int(usage.CandidatesTokenCount + usage.ThoughtsTokenCount)
	result.TotalTokens = int(usage.TotalTokenCount)
	return result
}

func googleVisibleParts(candidate *genai.Candidate) iter.Seq[*genai.Part] {
	return func(yield func(*genai.Part) bool) {
		if candidate.Content == nil {
			return
		}
		for _, part := range candidate.Content.Parts {
			if part != nil && !part.Thought && !yield(part) {
				return
			}
		}
	}
}

func googlePartImage(part *genai.Part) (dto.ImageData, bool) {
	if blob := part.InlineData; blob != nil && len(blob.Data) > 0 {
		return dto.ImageData{B64JSON: base64.StdEncoding.EncodeToString(blob.Data), MIMEType: blob.MIMEType}, true
	}
	if file := part.FileData; file != nil && file.FileURI != "" {
		return dto.ImageData{URL: file.FileURI, MIMEType: file.MIMEType}, true
	}
	return dto.ImageData{}, false
}

type googleStream struct {
	next       func() (*genai.GenerateContentResponse, error, bool)
	stop       func()
	pending    []*dto.StreamToken
	toolCounts map[int]int
	imageCount int
}

func (w *googleStream) Next(ctx context.Context) (*dto.StreamToken, error) {
	for len(w.pending) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err, ok := w.next()
		if !ok {
			return nil, io.EOF
		}
		if err != nil {
			return nil, err
		}
		if resp == nil {
			continue
		}
		for _, candidate := range resp.Candidates {
			if candidate != nil {
				w.appendCandidate(candidate)
			}
		}
		if resp.UsageMetadata != nil {
			usage := googleContentUsage(resp.UsageMetadata)
			w.pending = append(w.pending, &dto.StreamToken{Type: "usage", Usage: &usage})
		}
	}
	token := w.pending[0]
	w.pending = w.pending[1:]
	return token, nil
}

func (w *googleStream) appendCandidate(candidate *genai.Candidate) {
	index := int(candidate.Index)
	start := len(w.pending)
	finish := string(candidate.FinishReason)
	for part := range googleVisibleParts(candidate) {
		if part.Text != "" {
			w.pending = append(w.pending, &dto.StreamToken{Type: "text", Index: index, Text: part.Text})
		}
		if img, ok := googlePartImage(part); ok {
			w.pending = append(w.pending, googleImageToken(w.imageCount, img))
			w.imageCount++
		}
		if part.FunctionCall != nil {
			if w.toolCounts == nil {
				w.toolCounts = make(map[int]int)
			}
			i := w.toolCounts[index]
			w.toolCounts[index]++
			call := googleToolCall(part, index, i)
			delta := dto.ToolCallDelta{Index: i, ID: call.ID, Type: call.Type, Metadata: call.Metadata, Function: dto.ToolCallFunctionDelta{Name: call.Function.Name, Arguments: string(call.Function.Arguments)}}
			w.pending = append(w.pending, &dto.StreamToken{Type: "function_call", Index: index, ToolCalls: []dto.ToolCallDelta{delta}})
			finish = "tool_calls"
		}
	}
	if finish != "" || candidate.GroundingMetadata != nil {
		if len(w.pending) == start || w.pending[len(w.pending)-1].Type == "image" {
			kind := "finish"
			if finish == "" {
				kind = "event"
			}
			w.pending = append(w.pending, &dto.StreamToken{Type: kind, Index: index})
		}
		last := w.pending[len(w.pending)-1]
		last.FinishReason = finish
		if candidate.GroundingMetadata != nil {
			last.Metadata = map[string]any{"grounding_metadata": candidate.GroundingMetadata}
		}
	}
}

func (w *googleStream) Close() error {
	if w.stop != nil {
		w.stop()
	}
	return nil
}
