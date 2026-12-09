# omnigo - Go 语言 LLM 集成工具包

`omnigo` 是一个面向 Go 的 LLM 集成工具包，核心是统一的 adapter/relay 架构：

- 对外提供稳定统一的调用接口
- 对内隔离不同模型服务的差异
- 支持流式输出、结构化输出、工具调用等常见能力

它适合作为你业务中 LLM 访问层的基础组件。

## 目录

- [特性](#特性)
- [支持的服务商](#支持的服务商)
- [安装](#安装)
- [快速开始](#快速开始)
- [快速参考](#快速参考)
- [高级用法](#高级用法)
- [最佳实践](#最佳实践)
- [项目状态](#项目状态)
- [贡献](#贡献)
- [许可证](#许可证)

## 特性

- **统一调用 API**：屏蔽不同服务商的请求格式差异。
- **可扩展的 Provider Registry**：内置多家文本、图片、视频服务商，支持自定义扩展。
- **流式与非流式统一处理**：一套接口支持 streaming 与非 streaming。
- **结构化输出与校验**：支持 JSON Schema 校验与提示词结构化。
- **可配置性强**：支持环境变量加载 + 代码选项式配置。
- **日志与重试**：内置日志级别与重试策略。

## 支持的服务商

当前内置 Provider Spec（可扩展）：

- OpenAI (`openai`)
- Groq (`groq`，OpenAI 兼容协议)
- Moonshot / Kimi (`moonshot`，OpenAI 兼容协议)
- Anthropic / Claude (`anthropic`)
- Ali / DashScope (`ali`)
- Volcengine Ark / 火山方舟 (`ark`)
- Google / Gemini (`google`)
- Vidu (`vidu`)
- Kling AI (`kling`)
- Pai / PixVerse (`pai`)
- 第三方完整 URL (`custom`)
- NewAPI 素材库（`newapi`）
- NewAPI Ark 素材库（`newapi_ark`）

> 说明：LLM 服务商名称传给 `SetProvider(...)`；素材库服务商名称传给 `NewAssetClient(...)`。

模型名称由调用方指定，可用模型以账号所在区域及官方控制台为准。`jimeng` 未注册，火山视觉的即梦 `req_key` / AK-SK 协议与 `ark` 协议不同，不能互换。逐项检查结果与官方来源见 [服务商检查记录](docs/provider-review.md)。

新增协议和调用方式见 [服务商能力与迁移说明](docs/provider-capabilities.md)：包括 Responses／图像流式、Claude 多模态及工具调用、Google Interactions、Google／Ark 工具调用、Wan 原生素材、Kling `/tasks` 协议，以及流式缓冲与重试边界。

### NewAPI Ark 素材库

素材库统一通过 `NewAssetClient(...)` 创建，根据 `AssetProvider` 选择具体协议。NewAPI Ark 调用方需要显式配置网关 BaseURL，也兼容以 `/v1/ark/asset` 结尾的完整 Action endpoint。

```go
client, err := omnigo.NewAssetClient(
    omnigo.AssetProviderNewAPIArk,
    &omnigo.AssetConfig{
        APIKey:  os.Getenv("NEWAPI_API_KEY"),
        BaseURL: os.Getenv("NEWAPI_ARK_ASSET_BASE_URL"),
    },
)
if err != nil {
    log.Fatal(err)
}

group, err := client.CreateAssetGroup(context.Background(), &omnigo.CreateAssetGroupRequest{
    GroupName:   "虚拟人素材",
    Description: "视频生成使用的形象素材",
})
if err != nil {
    log.Fatal(err)
}

asset, err := client.CreateAsset(context.Background(), &omnigo.CreateAssetRequest{
    AssetName:    "host-front",
    AssetURL:     "https://cdn.example.com/host-front.jpg",
    AssetType:    omnigo.NewAPIArkAssetTypeImage,
    CloudGroupID: group.CloudGroupID,
})
if err != nil {
    log.Fatal(err)
}

detail, err := client.GetAsset(context.Background(), asset.CloudAssetID)
```

NewAPI Ark 使用 API Key Bearer 鉴权，`BaseURL` 为必填项。素材组走 `/v1/ark/asset` Action 接口，内置 `Version=2024-01-01`；素材走 `/v1/assets` REST 接口，创建使用 `/v1/assets/upload`。其字符串资源 ID 分别映射到统一结果的 `CloudGroupID` 和 `CloudAssetID`。创建素材将 `Purpose`（未设置时使用 `AssetName`）映射为 `purpose`，只登记公网 URL，不支持 Base64 或 multipart 文件上传。

### Kling AI 示例

```go
videoReq := &dto.MediaRequest{
    Type:     dto.MediaTypeVideo,
    Model:    "kling-v2-6",
    Duration: 5,
    Size:     "16:9",
    Messages: []dto.Message{
        {Role: "user", Content: "一只可爱的小兔子，戴着眼镜，坐在桌边，看报纸"},
    },
    Extra: map[string]interface{}{
        "task_type": "text-to-video",
        "mode":      "pro",
        "sound":     "on",
    },
}

llm, err := omnigo.NewLLM(
    omnigo.SetProvider("kling"),
    omnigo.SetModel("kling-v2-6"),
    omnigo.SetAPIKey(os.Getenv("KLING_API_KEY")),
)
```

### Pai / PixVerse 示例

```go
videoReq := &dto.MediaRequest{
    Type:     dto.MediaTypeVideo,
    Model:    "v6",
    Duration: 5,
    Size:     "16:9",
    Messages: []dto.Message{
        {Role: "user", Content: "一只机械狐狸在雪夜森林里奔跑，镜头跟拍"},
    },
    Extra: map[string]interface{}{
        "quality":    "540p",
        "water_mark": false,
    },
}

llm, err := omnigo.NewLLM(
    omnigo.SetProvider("pai"),
    omnigo.SetModel("v6"),
    omnigo.SetAPIKey(os.Getenv("PAI_API_KEY")),
)
```

当前 `pai` 适配已支持这些视频能力：

- `text-to-video`
- `image-to-video`
- `transition`
- `extend`
- `swap`
- `multi-transition`
- `mimic`
- `lip-sync`
- `mask-selection`
- `sound-effect`
- `restyle`
- `restyle` list query
- `modify`

说明：

- `image-to-video`、`transition`、`mimic`、`multi-transition` 在缺少 `img_id` 时会自动上传图片。
- `extend`、`swap`、`mimic`、`lip-sync` 需要通过 `extra` 传入官方接口要求的 `source_video_id` 或 `video_media_id`。
- `mask-selection` 是同步辅助接口，当前会把官方返回 JSON 放到 `MediaResponse.Text`，并把 `keyframe_url` 映射到 `MediaResponse.URL`。
- `swap` 支持 `extra.auto_mask_selection=true`，会先调用 `mask-selection` 自动补 `keyframe_id` 和首个 `mask_id`。
- `ListTasks(..., map[string]string{\"mode\": \"restyle\"})` 现在会返回 Pai 官方 `restyle/list` 中的可用风格项。
- `modify` 已接入，官方文档已标记为 `released`；关键帧参数使用 `extra.keyframe_id`。

### 第三方完整 URL 示例

协议为扁平 JSON、使用 Bearer Token 的异步任务接口，可以统一走 `custom`，无需为每个服务商新增 adapter。`SetEndpoint` 必须传创建任务的完整 URL，而不是只传域名：

```go
client, err := omnigo.NewLLM(
    omnigo.SetProvider("custom"),
    omnigo.SetModel("seedance-2.0-fast-480p"),
    omnigo.SetEndpoint("https://ai.xxxx.cn/v1/videos"),
    omnigo.SetAPIKey(os.Getenv("API_KEY")),
)
if err != nil {
    log.Fatal(err)
}

resp, err := client.Media(context.Background(), &dto.MediaRequest{
    Type:     dto.MediaTypeVideo,
    Prompt:   "雨夜霓虹街道，镜头缓慢推进，电影感光影",
    Duration: 8,
    Extra: map[string]interface{}{
        "aspect_ratio": "16:9",
    },
})
if err != nil {
    log.Fatal(err)
}

status, err := client.TaskStatus(context.Background(), resp.TaskID)
```

任务状态可以统一归一化，业务端无需维护不同服务商的字符串白名单：

```go
normalized, err := dto.NormalizeTaskStatus(status.Output.TaskStatus)
if err != nil {
    // normalized 仍保留上游原始值，可记录后再决定兼容策略。
    log.Fatalf("unsupported task status %q: %v", normalized, err)
}

switch normalized {
case dto.TaskStatusQueued, dto.TaskStatusInProgress:
    // 继续轮询
case dto.TaskStatusSucceeded:
    log.Println(status.Output.VideoURL)
case dto.TaskStatusFailed:
    log.Fatal(status.Output.Message)
}
```

`NormalizeTaskStatus` 会将 `pending/submitted/not_start/created/queueing` 映射为 `queued`，将 `running/processing/in_progress` 映射为 `in_progress`，将 `succeed/success/completed` 映射为 `succeeded`，并将 `failure/error/rejected/cancelled/canceled` 映射为 `failed`。也可直接使用 `dto.IsPending`、`dto.IsSucceeded`、`dto.IsFailed`。未知状态会保留原始值，并返回可通过 `errors.Is(err, dto.ErrUnsupportedTaskStatus)` 判断的兼容性错误。

`TaskStatus` 优先使用 `SetPollingURL`，未设置时查询 `SetEndpoint` 后追加 `/{task_id}` 的地址。轮询地址支持 `{task_id}` 占位符；也可以在单次查询中传入完整 URL 模板覆盖配置：

```go
status, err := client.TaskStatus(context.Background(), resp.TaskID, map[string]string{
    "endpoint": "https://api.example.com/tasks/{task_id}/result",
})
```

查询响应中的视频地址不在顶层 `video_url` 时，可以通过 `video_url_path` 指定点分隔字段路径。`video_url_path` 只用于本地解析，不会发送给第三方 API：

```go
status, err := client.TaskStatus(context.Background(), resp.TaskID, map[string]string{
    "video_url_path": "metadata.url",
})
```

顶层字段使用 `"video_url"`，嵌套字段使用 `"metadata.url"`。解析结果会同时写入 `status.Output.URL` 和 `status.Output.VideoURL`。

`MediaRequest.Extra` 会平铺到请求 JSON，并覆盖同名通用字段。额外鉴权或租户 Header 可通过 `SetExtraHeaders` 设置；其中的 `Authorization` 会覆盖默认的 `Bearer <APIKey>`。完整示例见 `examples/custom/generate_video.go`。

#### OpenAI 兼容异步图片

第三方图片接口使用 OpenAI 请求字段但只走异步任务时，仍使用 `custom` 并把 `SetEndpoint` 设置为完整创建 URL：

```go
client, err := omnigo.NewLLM(
    omnigo.SetProvider("custom"),
    omnigo.SetModel("nano-banana-pro-1k"),
    omnigo.SetEndpoint("https://ai.xxxx.cn/v1/images/generations"),
    omnigo.SetAPIKey(os.Getenv("API_KEY")),
)

created, err := client.Media(context.Background(), &dto.MediaRequest{
    Type:       dto.MediaTypeImage,
    Prompt:     "电影感城市夜景",
    Resolution: "1K",
    Extra: map[string]interface{}{
        "aspect_ratio": "16:9",
        "images": []string{"https://example.com/reference.png"},
    },
})
status, err := client.TaskStatus(context.Background(), created.TaskID)
```

`custom` 图片请求固定发送 `async=true`，不实现同步图片返回。`Resolution` 会映射为 `output_resolution`；公共字段中的 `seed` 和 `response_format` 不会发送，且 `n` 仅支持 1。查询响应中的 `data[0].url` 会映射到 `TaskStatusResponse.Output.URL`。

当完整创建 URL 以 `/images/edits` 结尾时，`custom` 自动发送 multipart 请求。通过 `Extra.image`/`Extra.images` 传入最多 9 张图片，通过 `Extra.mask` 传入一个蒙版；支持公网 URL、data URI、Base64 和本地文件路径，单个文件最大 10MB。

官方 `openai` adapter 默认仍使用同步图片 generation/edit。传入 `Extra["async"]=true` 时，创建请求继续使用 OpenAI 标准 generation/edit 协议（`async` 不会发送给上游），但会从响应中提取 `id/task_id` 并启用 `TaskStatus` 查询。轮询地址通过 `SetPollingURL` 配置；地址包含 `{task_id}` 时会替换占位符，否则会在末尾追加任务 ID：

```go
client, err := omnigo.NewLLM(
    omnigo.SetProvider("openai"),
    omnigo.SetModel("gpt-image-1"),
    omnigo.SetEndpoint("https://api.example.com/v1"),
    omnigo.SetPollingURL("https://api.example.com/v1/images/generations/{task_id}"),
    omnigo.SetAPIKey(os.Getenv("API_KEY")),
)

created, err := client.Media(context.Background(), &dto.MediaRequest{
    Type:   dto.MediaTypeImage,
    Prompt: "电影感城市夜景",
    Extra:  map[string]interface{}{"async": true},
})
status, err := client.TaskStatus(context.Background(), created.TaskID)
```

不兼容 OpenAI 标准创建协议、需要平铺第三方字段或自定义完整创建 URL 时，继续使用 `custom`。完整示例见 `examples/custom/image/generate_image.go`。

## 安装

```bash
go get github.com/YspCoder/omnigo
```

## 快速开始

### 基本用法

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "time"

    "github.com/YspCoder/omnigo"
)

func main() {
    apiKey := os.Getenv("OPENAI_API_KEY")
    if apiKey == "" {
        log.Fatalf("OPENAI_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("openai"),
        omnigo.SetModel("gpt-4o-mini"),
        omnigo.SetAPIKey(apiKey),
        omnigo.SetMaxTokens(200),
        omnigo.SetTimeout(30*time.Second),
        omnigo.SetLogLevel(omnigo.LogLevelInfo),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    ctx := context.Background()
    prompt := omnigo.NewPrompt("用一句话解释递归")

    resp, err := llm.Generate(ctx, prompt)
    if err != nil {
        log.Fatalf("generate failed: %v", err)
    }

    fmt.Println(resp)
}
```

## 快速参考

### 创建 LLM 与配置

```go
llm, err := omnigo.NewLLM(
    omnigo.SetProvider("openai"),
    omnigo.SetModel("gpt-4o-mini"),
    omnigo.SetAPIKey("your-api-key"),
    omnigo.SetSystemPrompt("你是一个严谨的中文助手"),
    omnigo.SetTemperature(0.7),
    omnigo.SetMaxTokens(300),
)
```

也可以通过环境变量配置默认 system prompt：

```bash
export LLM_SYSTEM_PROMPT="你是一个严谨的中文助手"
export LLM_SYSTEM_PROMPT_CACHE_TYPE="ephemeral"
```

### 请求配置与重试

未设置 `SetEndpoint` 时使用 Provider Registry 中的默认地址；显式设置的地址优先。通过 `adapter.RegisterProvider` 注册的服务商可直接由 `omnigo.NewLLM` 使用。

客户端在构造时保存配置快照，之后修改原配置不会改变已有客户端。实例方法 `SetSystemPrompt`、`SetOption` 和日志级别设置仍可更新该实例；更换服务商、认证或连接设置时创建新客户端。HTTP client 的配置独立复制，底层 Transport 与连接池继续复用。

文本 `Media` / `StreamMedia` 请求可以只填写 `Prompt`：没有非 system 消息时会自动转为 user 消息；已有会话（包括工具调用和工具结果）优先，调用方的请求不会被改写。服务商声明使用原生媒体路由时仍由适配器处理 `Prompt`。

OpenAI 及其兼容协议的文本调用支持 `SetTemperature`、`SetTopP`、`SetFrequencyPenalty`、`SetPresencePenalty`、`SetSeed`，流式与非流式共用这些参数。`SetOption` 的同名字段覆盖配置值；`SetTemperature(0)` 和 `SetTopP(0)` 会明确发送零值。

Google 和 Ark 的文本请求也会保留显式设置的零温度；单次 `Options["temperature"]` 优先于请求中的 `Temperature`。

OpenAI adapter 的聊天、流式连接、图片创建、Responses 和任务查询共用以下设置：

- `SetExtraHeaders` 设置额外 Header，同名 Header 会覆盖默认值，包括 `Authorization`。
- `SetTimeout` 为单次 HTTP 请求的超时，包含读取响应体；未设置或设置为零时不配置客户端超时。整个调用及重试过程的总时间由调用方的 context deadline 控制。
- `SetMaxRetries(0)` 禁用重试；大于零时，在连接错误、HTTP 408/409/429/5xx 等可重试情况下重试。无法重放请求体时不重试。
- `SetRetryDelay` 设置指数退避的初始间隔，默认 2 秒、退避上限 30 秒；有效的上游 `Retry-After` / `Retry-After-Ms` 优先，最长接受 60 秒。context 取消会中断等待。
- `SetProxy` 保留已有 `http.Transport` 的连接池、TLS 等设置。提供自定义 RoundTripper 时，应在该 RoundTripper 内配置代理。

重试只处理请求建立阶段，已开始读取的流不会自动重新生成。其他服务商的原生协议能力以各自 adapter 为准。

### Prompt 结构化

```go
prompt := omnigo.NewPrompt(
    "解释递归，并给一个简短示例",
    omnigo.WithContext("面向初学者"),
    omnigo.WithDirectives("简洁", "给出示例"),
    omnigo.WithOutput("分为定义、示例、注意事项"),
    omnigo.WithMaxLength(500),
)
```

### JSON Schema 校验

```go
type Result struct {
    Topic      string   `json:"topic"`
    Pros       []string `json:"pros"`
    Cons       []string `json:"cons"`
    Conclusion string   `json:"conclusion"`
}

prompt := omnigo.NewPrompt(
    "分析远程办公的优缺点",
    omnigo.WithOutput("用 JSON 输出 topic/pros/cons/conclusion"),
)

resp, err := llm.Generate(ctx, prompt, omnigo.WithJSONSchemaValidation())
if err != nil {
    log.Fatalf("generate failed: %v", err)
}

resp = omnigo.CleanResponse(resp)
```

### 流式输出

```go
prompt := omnigo.NewPrompt("写一段简短的产品介绍")
stream, err := llm.Stream(ctx, prompt)
if err != nil {
    log.Fatalf("stream failed: %v", err)
}
defer stream.Close()

for {
    token, err := stream.Next(ctx)
    if err != nil {
        break
    }
    fmt.Print(token.Text)
}
```

补充说明：

1. OpenAI 兼容服务的流式响应使用 OpenAI 事件格式；Google 等原生协议由各自 adapter 处理。
2. OpenAI adapter 会在流式请求体中自动加入：
   - `"stream": true`
   - `"stream_options": { "include_usage": true }`
3. OpenAI 流式事件保留 `ToolCalls`、`Usage` 和 `FinishReason`。工具调用的 `Function.Arguments` 是字符串分片，按 `token.Index`（候选回复）和 `call.Index`（工具调用）累积后再解析 JSON。
4. `Type` 可为 `text`、`function_call`、`finish` 或 `usage`。继续读取至 `io.EOF` 才能接收到末尾的用量统计。
5. OpenAI、Google 和 Ark 文本流，以及 Ark 图片流，支持通过 `Next(ctx)` 的 context 取消中断当前读取并关闭流；调用结束仍应执行 `Close()`。
6. 媒体流的最终 URL 以正常 token 返回，下一次 `Next` 才返回 `io.EOF`；流到达终态后不再继续轮询，Ark 视频任务的 `cancelled` 也按失败终态结束。

### 流式对话示例（OpenAI）

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
)

func main() {
    apiKey := os.Getenv("OPENAI_API_KEY")
    if apiKey == "" {
        log.Fatal("OPENAI_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("openai"),
        omnigo.SetModel("gpt-4o-mini"),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    ctx := context.Background()
    prompt := omnigo.NewPrompt("用三句话解释递归")

    stream, err := llm.Stream(ctx, prompt)
    if err != nil {
        log.Fatalf("stream failed: %v", err)
    }
    defer stream.Close()

    for {
        token, err := stream.Next(ctx)
        if err != nil {
            break
        }
        fmt.Print(token.Text)
    }
}
```

### 流式对话示例（Ali / DashScope）

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
)

func main() {
    apiKey := os.Getenv("DASHSCOPE_API_KEY")
    if apiKey == "" {
        log.Fatal("DASHSCOPE_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("ali"),
        omnigo.SetModel("qwen-plus"),
        omnigo.SetAPIKey(apiKey),
        omnigo.SetEndpoint("https://dashscope.aliyuncs.com/compatible-mode/v1"),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    ctx := context.Background()
    prompt := omnigo.NewPrompt("用三句话解释递归")

    stream, err := llm.Stream(ctx, prompt)
    if err != nil {
        log.Fatalf("stream failed: %v", err)
    }
    defer stream.Close()

    for {
        token, err := stream.Next(ctx)
        if err != nil {
            break
        }
        fmt.Print(token.Text)
    }
}
```

## 高级用法

### 环境变量配置

可通过环境变量配置默认值（部分示例）：

- `LLM_PROVIDER`
- `LLM_MODEL`
- `LLM_ENDPOINT`
- `LLM_TEMPERATURE`
- `LLM_MAX_TOKENS`
- `LLM_TIMEOUT`
- `LLM_MAX_RETRIES`
- `LLM_RETRY_DELAY`
- `LLM_LOG_LEVEL`
- `LLM_ENABLE_CACHING`
- `LLM_ENABLE_STREAMING`

API Key 会自动从 `*_API_KEY` 形式的环境变量中加载（如 `OPENAI_API_KEY`）。

### 图像生成（示例）

> 注意：Ali 的图片生成走 `multimodal-generation` 接口（结构体为 `AliMultimodalGenerationRequest`）。以下示例以 `openai` 与 `ali` 各给一个。

```go
package main

import (
    "context"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
    "github.com/YspCoder/omnigo/dto"
)

func main() {
    apiKey := os.Getenv("OPENAI_API_KEY")
    if apiKey == "" {
        log.Fatal("OPENAI_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("openai"),
        omnigo.SetModel("your-image-model"),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

resp, err := llm.Media(context.Background(), &dto.MediaRequest{
    Type:           dto.MediaTypeImage,
    Model:          "your-image-model",
    Messages:       []dto.Message{{Role: "user", Content: "一只戴着墨镜的猫在沙滩上"}},
    N:              1,
    Size:           "1024x1024",
    ResponseFormat: "url",
})
    if err != nil {
        log.Fatalf("image failed: %v", err)
    }

    if len(resp.Data) > 0 {
        log.Println("image url:", resp.Data[0].URL)
    }
}
```

#### 图像生成示例（Ali / DashScope）

```go
package main

import (
    "context"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
    "github.com/YspCoder/omnigo/dto"
)

func main() {
    apiKey := os.Getenv("DASHSCOPE_API_KEY")
    if apiKey == "" {
        log.Fatal("DASHSCOPE_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("ali"),
        omnigo.SetModel("qwen-image-max"),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    req := &dto.MediaRequest{
        Type:     dto.MediaTypeImage,
        Model:    "qwen-image-max",
        Messages: []dto.Message{{Role: "user", Content: "一只戴着墨镜的猫在沙滩上"}},
        N:        1,
        Size:     "1024x1024",
        Extra: map[string]interface{}{
            "negative_prompt": "低质量, 模糊",
            "prompt_extend":   true,
            "watermark":       false,
        },
    }

    resp, err := llm.Media(context.Background(), req)
    if err != nil {
        log.Fatalf("image failed: %v", err)
    }

    log.Println("image url:", resp.URL)
}
```

### 视频生成示例（Ali / DashScope）

```go
package main

import (
    "context"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
    "github.com/YspCoder/omnigo/dto"
)

func main() {
    apiKey := os.Getenv("DASHSCOPE_API_KEY")
    if apiKey == "" {
        log.Fatal("DASHSCOPE_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("ali"),
        omnigo.SetModel("wan2.2-kf2v-flash"),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    req := &dto.MediaRequest{
        Type:     dto.MediaTypeVideo,
        Model:    "wan2.2-kf2v-flash",
        Messages: []dto.Message{{Role: "user", Content: "写实风格，一只黑色小猫好奇地看向天空"}},
        Extra: map[string]interface{}{
            "first_frame_url": "https://wanx.alicdn.com/material/20250318/first_frame.png",
            "last_frame_url":  "https://wanx.alicdn.com/material/20250318/last_frame.png",
            "resolution":      "480P",
            "prompt_extend":   true,
        },
    }

    resp, err := llm.Media(context.Background(), req)
    if err != nil {
        log.Fatalf("video failed: %v", err)
    }

    log.Println("task_id:", resp.TaskID)
    log.Println("status:", resp.Status)
}
```

### 任务状态查询示例（Ali / DashScope）

```go
package main

import (
    "context"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
)

func main() {
    apiKey := os.Getenv("DASHSCOPE_API_KEY")
    if apiKey == "" {
        log.Fatal("DASHSCOPE_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("ali"),
        omnigo.SetModel("wan2.2-kf2v-flash"),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    resp, err := llm.TaskStatus(context.Background(), "your-task-id")
    if err != nil {
        log.Fatalf("task status failed: %v", err)
    }

    log.Println("status:", resp.Output.TaskStatus)
    log.Println("video_url:", resp.Output.VideoURL)
}
```

### 视频生成后轮询任务状态（Ali / DashScope）

```go
package main

import (
    "context"
    "log"
    "os"
    "time"

    "github.com/YspCoder/omnigo"
    "github.com/YspCoder/omnigo/dto"
)

func main() {
    apiKey := os.Getenv("DASHSCOPE_API_KEY")
    if apiKey == "" {
        log.Fatal("DASHSCOPE_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("ali"),
        omnigo.SetModel("wan2.2-kf2v-flash"),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    req := &dto.MediaRequest{
        Type:     dto.MediaTypeVideo,
        Model:    "wan2.2-kf2v-flash",
        Messages: []dto.Message{{Role: "user", Content: "写实风格，一只黑色小猫好奇地看向天空"}},
        Extra: map[string]interface{}{
            "first_frame_url": "https://wanx.alicdn.com/material/20250318/first_frame.png",
            "last_frame_url":  "https://wanx.alicdn.com/material/20250318/last_frame.png",
            "resolution":      "480P",
            "prompt_extend":   true,
        },
    }

    resp, err := llm.Media(context.Background(), req)
    if err != nil {
        log.Fatalf("video failed: %v", err)
    }
    if resp.TaskID == "" {
        log.Fatalf("empty task id")
    }

    for {
        status, err := llm.TaskStatus(context.Background(), resp.TaskID)
        if err != nil {
            log.Fatalf("task status failed: %v", err)
        }

        log.Println("status:", status.Output.TaskStatus)
        if status.Output.TaskStatus == "SUCCEEDED" || status.Output.TaskStatus == "FAILED" || status.Output.TaskStatus == "CANCELED" {
            log.Println("video_url:", status.Output.VideoURL)
            break
        }

        time.Sleep(5 * time.Second)
    }
}
```

### 视频生成示例 (Volcengine Ark / 火山方舟)

使用 `ark` 调用方舟视频任务 API。将 `ARK_VIDEO_MODEL` 设置为控制台中已开通的视频模型或推理接入点 ID。完整示例见 `examples/ark/video/generate_video.go`。

```go
package main

import (
    "context"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
    "github.com/YspCoder/omnigo/dto"
)

func main() {
    apiKey := os.Getenv("ARK_API_KEY")
    if apiKey == "" {
        log.Fatal("ARK_API_KEY is not set")
    }
    model := os.Getenv("ARK_VIDEO_MODEL")
    if model == "" {
        log.Fatal("ARK_VIDEO_MODEL is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("ark"),
        omnigo.SetModel(model),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    req := &dto.MediaRequest{
        Type:     dto.MediaTypeVideo,
        Messages: []dto.Message{{Role: "user", Content: "赛博朋克风格的白兔执行官在指挥中心，全息屏闪烁"}},
        Extra: map[string]interface{}{
            "image": "https://example.com/character.png", // 可选的首帧图
        },
    }

    resp, err := llm.Media(context.Background(), req)
    if err != nil {
        log.Fatalf("video generation failed: %v", err)
    }

    log.Printf("Task Submitted. ID: %s, Status: %s", resp.TaskID, resp.Status)
}
```

### 视频生成示例 (Vidu)

Vidu 适配器目前覆盖以下视频能力：

- `text-to-video`
- `image-to-video`
- `reference-to-video`
- `start-end-to-video`
- `multi-frame`
- `reference-to-image`
- `text-to-audio`
- `timing-to-audio`
- `text-to-speech`
- `voice-clone`
- `lip-sync`

支持两种路由方式：

- 推荐：通过 `Extra["mode"]` 显式指定能力
- 兼容：只传 `Type` 时，omnigo 会按 `Type + Model + 输入形态` 自动适配  
  例如 `Type=video` 会按图片数 / `subjects` / `frames` 自动区分图生、参考生、首尾帧、多帧；`Type=text` 在 Vidu 下会按模型名称优先路由到音频/TTS能力，而不是聊天接口

```go
package main

import (
    "context"
    "log"
    "os"
    "time"

    "github.com/YspCoder/omnigo"
    "github.com/YspCoder/omnigo/dto"
)

func main() {
    apiKey := os.Getenv("VIDU_API_KEY")
    if apiKey == "" {
        log.Fatal("VIDU_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("vidu"),
        omnigo.SetModel("viduq2"),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("create LLM failed: %v", err)
    }

    req := &dto.MediaRequest{
        Type:       dto.MediaTypeVideo,
        Model:      "viduq2",
        Messages:   []dto.Message{{Role: "user", Content: "一个机器人站在雨夜霓虹街头，镜头缓慢推进"}},
        Size:       "16:9",
        Duration:   5,
        Resolution: "720p",
        Extra: map[string]interface{}{
            "mode":               "text-to-video",
            "movement_amplitude": "medium",
            "bgm":                true,
        },
    }

    resp, err := llm.Media(context.Background(), req)
    if err != nil {
        log.Fatalf("video generation failed: %v", err)
    }
    log.Printf("Task submitted. ID=%s Status=%s", resp.TaskID, resp.Status)

    for {
        status, err := llm.TaskStatus(context.Background(), resp.TaskID)
        if err != nil {
            log.Fatalf("query task failed: %v", err)
        }
        log.Println("status:", status.Output.TaskStatus)
        if status.Output.TaskStatus == "success" {
            log.Println("video_url:", status.Output.VideoURL)
            break
        }
        if status.Output.TaskStatus == "failed" {
            log.Fatalf("video failed: %s", status.Output.Message)
        }
        time.Sleep(5 * time.Second)
    }
}
```

Vidu 的 `Extra` 入参约定：

- `mode`: `text-to-video` / `image-to-video` / `reference-to-video` / `start-end-to-video` / `multi-frame`
- `mode`: `reference-to-image` / `text-to-audio` / `timing-to-audio` / `text-to-speech` / `voice-clone` / `lip-sync`
- `image` 或 `images`: 图生/首尾帧输入图片 URL
- `start_image`, `end_image`: 首尾帧模式
- `subjects`: 参考生视频主体数组，原样透传到 Vidu
- `frames`: 多帧模式帧数组，原样透传到 Vidu
- `style`, `movement_amplitude`, `bgm`, `callback_url`, `off_peak`, `watermark`, `wm_position`, `wm_url`, `payload`, `meta_data`: Vidu 扩展参数
- `lip-sync` 建议直接把官方接口字段放进 `Extra`，例如 `video_url`、`audio_url`、`text`、`voice` 等，omnigo 会原样透传到 Vidu

图片与音频调用示例：

```go
// 参考生图
imgReq := &dto.MediaRequest{
    Type:       dto.MediaTypeImage,
    Model:      "vidu2.0",
    Messages:   []dto.Message{{Role: "user", Content: "生成一张角色一致的海报图"}},
    Size:       "1:1",
    Resolution: "2k",
    Extra: map[string]interface{}{
        "mode": "reference-to-image",
        "subjects": []map[string]interface{}{
            {"images": []string{"https://example.com/character.png"}},
        },
    },
}

// 文生音频
audioReq := &dto.MediaRequest{
    Type:     dto.MediaTypeAudio,
    Model:    "vidu2.0",
    Messages: []dto.Message{{Role: "user", Content: "雨夜城市环境音，远处有列车经过"}},
    Extra: map[string]interface{}{
        "mode": "text-to-audio",
    },
}

// 语音合成
ttsReq := &dto.MediaRequest{
    Type:  dto.MediaTypeAudio,
    Model: "vidu2.0",
    Extra: map[string]interface{}{
        "mode":  "text-to-speech",
        "text":  "欢迎使用 omnigo 接入 Vidu。",
        "voice": "your_voice_id",
    },
}
```

任务接口：

```go
status, err := llm.TaskStatus(ctx, "your-task-id")
if err != nil {
    log.Fatal(err)
}
log.Println(status.Output.TaskStatus, status.Output.URL)

tasks, err := llm.ListTasks(ctx, map[string]string{
    "page_num":  "1",
    "page_size": "20",
})
if err != nil {
    log.Fatal(err)
}
log.Println("total:", tasks.Total, "items:", len(tasks.Items))
```

其中 `subjects` / `frames` 建议直接按 Vidu 官方接口结构传入，omnigo 不额外重写其内部字段。

### 文本生成示例 (Google / Gemini)

Google 适配器默认使用 `google.golang.org/genai` 的 Gemini API 后端，聊天、Imagen 图像与 Veo 视频分别走对应接口；也可通过 `SetChatProtocol("interactions")` 显式选择 Interactions。新协议用法见 [能力说明](docs/provider-capabilities.md)。请通过 `GOOGLE_MODEL` 指定账号可用的 Gemini 模型。

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
)

func main() {
    apiKey := os.Getenv("GOOGLE_API_KEY")
    if apiKey == "" {
        log.Fatal("GOOGLE_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("google"),
        omnigo.SetModel(os.Getenv("GOOGLE_MODEL")),
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("failed to create llm: %v", err)
    }

    ctx := context.Background()
    prompt := omnigo.NewPrompt("你好，请介绍一下你自己")

    resp, err := llm.Generate(ctx, prompt)
    if err != nil {
        log.Fatalf("generate failed: %v", err)
    }

    fmt.Println("Response:", resp)
}
```

### 图像生成示例 (Google / Gemini)

Google 适配器对不同模型使用不同接口：

- `imagen-*` 图像模型走 `predict`
- `gemini-*` 原生图像生成模型走 `GenerateContent`，并通过 `responseModalities=["TEXT","IMAGE"]` 返回图像
- Veo 视频模型走 `predictLongRunning`，使用返回的任务 ID 查询结果

Nano Banana 3 的模型名为 `gemini-nano-banana-3`。8K、放大、透明 PNG、掩码、分层 SVG 和图文混排的请求参数见 [Nano Banana 3 用法](docs/provider-capabilities.md#google-nano-banana-3)。

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/YspCoder/omnigo"
    "github.com/YspCoder/omnigo/dto"
)

func main() {
    apiKey := os.Getenv("GOOGLE_API_KEY")
    if apiKey == "" {
        log.Fatal("GOOGLE_API_KEY is not set")
    }

    llm, err := omnigo.NewLLM(
        omnigo.SetProvider("google"),
        omnigo.SetModel(os.Getenv("GOOGLE_IMAGE_MODEL")), // 指定可用的 Imagen 或 Gemini 图像模型
        omnigo.SetAPIKey(apiKey),
    )
    if err != nil {
        log.Fatalf("failed to create llm: %v", err)
    }

    req := &dto.MediaRequest{
        Type:     dto.MediaTypeImage,
        Messages: []dto.Message{{Role: "user", Content: "A sophisticated white rabbit in a sharp navy suit, cinematic lighting"}},
        Size:     "1:1", // 纵横比
    }

    resp, err := llm.Media(context.Background(), req)
    if err != nil {
        log.Fatalf("image failed: %v", err)
    }

    if resp.URL != "" {
        fmt.Println("Image URL/Data:", resp.URL)
    } else if resp.TaskID != "" {
        fmt.Println("Async Task ID:", resp.TaskID)
    }
}
```

### 视频生成支持范围

视频生成请使用上面的 Ali、Ark、Vidu、Kling、Pai 示例，或使用 Google Veo 与第三方 `custom` 协议。当前 `openai` adapter 的 `Media` 仅实现图片生成和编辑，尚未接入 OpenAI 官方视频 API。

## 最佳实践

1. **清晰结构化提示词**：结合 `WithContext` / `WithDirectives` / `WithOutput` 让输出稳定。
2. **显式限制输出长度**：使用 `WithMaxLength` 或 `SetMaxTokens`。
3. **合理的重试与日志级别**：生产环境建议设置 `SetMaxRetries` 与 `SetLogLevel`。
4. **结构化输出时启用校验**：结合 `WithJSONSchemaValidation` 与 `CleanResponse`。

## 项目状态

该项目仍在快速迭代中，API 可能会有调整。欢迎反馈与 PR。

## 贡献

- 提交 Issue 或 PR 之前请先简单描述问题/需求。
- 新增 Provider 请参考 `adapter/registry.go` 的结构。
- 本地回归检查：`go test -race ./... -skip 'Live$'` 和 `go vet ./...`。名称以 `Live` 结尾的测试需要真实 API，默认 CI 会跳过。

## 许可证

MIT License
