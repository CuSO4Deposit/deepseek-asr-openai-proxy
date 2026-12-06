# openai-asr-gateway

把 DeepSeek ASR 接到 OpenAI 的 `/v1/audio/transcriptions`。客户端改一下 base URL、填个 key，就能接着用原来的听写、输入法或语音笔记。

网关做这些事：

- 接收 OpenAI 的 multipart 转写请求，读 `file`、`model`、`response_format` 等字段
- WAV 和 Ogg Opus 直接送 DeepSeek；其他格式用 ffmpeg 转成 16 kHz 单声道 WAV
- 超过 110 秒的音频切段，逐段识别，再把文本拼起来
- 按 `response_format` 返回 json、text、verbose_json、srt 或 vtt

DeepSeek 的接口是 `POST https://api.deepseek.com/v1/tools/asr`，只收 16-bit PCM WAV 或 Ogg Opus，单文件 ≤ 8 MiB、时长 ≤ 120 秒。转码和切片由网关处理；做不到的事会直接报错，不会假装成功。

## 跑起来

```bash
docker build -t openai-asr-gateway .

docker run --rm \
  -p 127.0.0.1:8080:8080 \
  -e DEEPSEEK_API_KEY=sk-your-deepseek-key \
  openai-asr-gateway

curl -sS http://127.0.0.1:8080/healthz
# ok
```

也可以走 Compose：

```bash
cp .env.example .env
# 编辑 .env，填 DEEPSEEK_API_KEY
docker compose up -d --build
```

默认只监听 `127.0.0.1:8080`，上游用服务端的 `DEEPSEEK_API_KEY`。Docker 镜像里带了 ffmpeg。直接跑二进制时，没装 ffmpeg 也能启动，但只能收 WAV 和 Ogg Opus。

## 用 curl 试

WAV：

```bash
curl -sS http://127.0.0.1:8080/v1/audio/transcriptions \
  -H "Authorization: Bearer local" \
  -F file=@sample.wav \
  -F model=whisper-1
# {"text":"..."}
```

默认模式不校验客户端 token，`Authorization` 随便填。开了 `PROXY_TOKENS` 或透传之后，这里才需要真 token。

WebM / Opus：

```bash
ffmpeg -i sample.wav -c:a libopus -b:a 32k sample.webm

curl -sS http://127.0.0.1:8080/v1/audio/transcriptions \
  -H "Authorization: Bearer local" \
  -F file=@sample.webm \
  -F model=deepseek-asr \
  -F response_format=verbose_json
```

`response_format` 支持 `json`（默认）、`text`、`verbose_json`、`srt`、`vtt`。想要纯文本就加 `-F response_format=text`，其他格式同理。

看模型列表：

```bash
curl -sS http://127.0.0.1:8080/v1/models
# {"data":[{"id":"deepseek-asr","object":"model"}]}
```

`model` 可以是 `whisper-1`、`deepseek-asr`、`deepseek/deepseek-asr` 或空值，都会走 DeepSeek。其他值返回 `404 model_not_found`。

## 客户端怎么配

### Open WebUI

`Admin Settings → Audio → Speech-to-Text`：

- STT Engine：`OpenAI`
- API Base URL：`http://<gateway-host>:8080/v1`
- API Key：默认模式随便填；公网模式填 `PROXY_TOKENS` 里的某个 token
- Model：`whisper-1` 或 `deepseek-asr`

如果客户端自己会再补 `/v1`，Base URL 就填 `http://<gateway-host>:8080`。

### OpenLess 自定义渠道

在“自定义 OpenAI 兼容 ASR / Custom”里填：

- Base URL：`http://<gateway-host>:8080/v1`
- API Key：默认模式随便填；公网模式填代理 token
- Model：`whisper-1` 或 `deepseek-asr`

请求路径是固定的 `/v1/audio/transcriptions`，不需要额外的厂商参数。

### 其他客户端

只要支持“OpenAI 兼容 ASR”，能填 base URL 和 key，就能接：

```text
Base URL: http://<gateway-host>:8080/v1
API Key:  <任意值或代理 token>
```

## 配置

环境变量和命令行 flag 都能用。完整列表看：

```bash
./gateway --help
```

| 环境变量            | Flag                  | 默认值                     | 说明                                                     |
| ------------------- | --------------------- | -------------------------- | -------------------------------------------------------- |
| `LISTEN_ADDR`       | `--addr`              | `127.0.0.1:8080`           | 监听地址。Docker 镜像内默认 `0.0.0.0:8080`               |
| `DEEPSEEK_API_KEY`  | `--deepseek-api-key`  | 空                         | 默认模式的上游 key；除非开透传，否则必填                 |
| `DEEPSEEK_BASE_URL` | `--deepseek-base-url` | `https://api.deepseek.com` | 上游 base URL                                            |
| `PASSTHROUGH_AUTH`  | `--passthrough-auth`  | `false`                    | 把客户端 Bearer 原样转给 DeepSeek                        |
| `PROXY_TOKENS`      | `--proxy-tokens`      | 空                         | 逗号分隔的客户端 token 白名单                            |
| `PER_IP_RATE_LIMIT` | `--per-ip-rate-limit` | `30`                       | 每 IP 每分钟请求数；`0` 关闭                             |
| `MAX_CONCURRENT`    | `--max-concurrent`    | `8`                        | 进程内最大并发转写数                                     |
| `MAX_UPLOAD_MB`     | `--max-upload-mb`     | `64`                       | 请求体上限（MiB）                                        |
| `MAX_AUDIO_SECONDS` | `--max-audio-seconds` | `600`                      | 音频总时长上限，1..600 秒                                |
| `SEGMENT_SECONDS`   | `--segment-seconds`   | `110`                      | 上游切片长度，1..120 秒                                  |
| `FFMPEG_PATH`       | `--ffmpeg`            | `ffmpeg`                   | ffmpeg 路径；留空或找不到就不转码                        |
| `FFPROBE_PATH`      | `--ffprobe`           | `ffprobe`                  | ffprobe 路径；找不到时用内置 WAV/Ogg 解析                |
| `UPSTREAM_TIMEOUT`  | `--upstream-timeout`  | `12m`                      | 单次上游请求总超时                                       |
| `LOG_LEVEL`         | `--log-level`         | `info`                     | `debug` / `info` / `warn` / `error`                      |
| `TRUST_PROXY`       | `--trust-proxy`       | `false`                    | 信任 `X-Forwarded-For` / `X-Real-IP`，仅限可信反代后开启 |
| `METRICS_ENABLED`   | `--metrics-enabled`   | `true`                     | 是否暴露 `/metrics`                                      |

`MAX_AUDIO_SECONDS` 最大 600。`SEGMENT_SECONDS` 最大 120，默认 110，免得贴着上游的 120 秒上限。ffmpeg/ffprobe 都是可选的，缺了只会关掉对应能力，不会让进程起不来。

## 认证

| 模式              | 配置                      | 行为                                                   |
| ----------------- | ------------------------- | ------------------------------------------------------ |
| 本机默认          | `DEEPSEEK_API_KEY=...`    | 上游用服务端 key；客户端不强制认证                     |
| 本机 + 白名单     | 默认 + `PROXY_TOKENS=a,b` | 客户端必须带 `a` 或 `b`；上游仍用服务端 key            |
| 公网透传          | `PASSTHROUGH_AUTH=true`   | 客户端 Bearer 原样转发给 DeepSeek；没有 key 返回 `401` |
| 公网透传 + 白名单 | 透传 + `PROXY_TOKENS=...` | 客户端 token 必须命中白名单，然后作为上游 key 转发     |

客户端 token 可以放 header：

```http
Authorization: Bearer <token>
```

也可以放查询参数，方便 Open WebUI 这类客户端：

```text
?api_key=<token>
```

认证失败返回 OpenAI 形状的 `401`，`code` 是 `invalid_api_key`。

默认模式如果既没开透传、也没设 `PROXY_TOKENS`，转写接口不要求认证。这个状态只适合本机。CORS 又是全开的，所以本机浏览器里的网页也能打进来，花的是你的服务端 key。公网部署看后面的说明。

## 支持范围

| 项目                        | 行为                                                                                        |
| --------------------------- | ------------------------------------------------------------------------------------------- |
| 流式转写                    | 不支持。`stream=true` 返回 `400`，`error.code="stream_not_supported"`                       |
| 翻译                        | 不支持。`POST /v1/audio/translations` 返回 `501`，`error.code="translations_not_supported"` |
| 时间戳                      | 没有真实时间戳。`verbose_json` 只有一条 segment，`srt` / `vtt` 只有一条 cue                 |
| 单请求音频时长              | ≤ 10 分钟；超过直接 `413`                                                                   |
| 长音频                      | 超过 110 秒按 110 秒硬切，顺序上传，文本拼接；任一段失败则整个请求失败                      |
| 上游单段限制                | ≤ 120 秒、≤ 8 MiB；网关默认切 110 秒                                                        |
| WAV                         | 16-bit PCM；8k / 16k / 22.05k / 24k / 32k / 44.1k / 48k；单声道或双声道（上游只识别左声道） |
| Ogg Opus                    | 直接透传                                                                                    |
| 其他格式                    | 有 ffmpeg 时转 16 kHz 单声道 16-bit PCM WAV；没有 ffmpeg 返回 `415`                         |
| 无 ffmpeg 时的 Ogg          | ≤ 110 秒可透传；更长的需要 ffmpeg 切片，否则 `415`                                          |
| 语言                        | DeepSeek 自动识别 21 种；`language` 字段被忽略                                              |
| `prompt` / `temperature`    | 忽略，不报错                                                                                |
| `timestamp_granularities[]` | 忽略，不报错；没有词级时间戳                                                                |
| 说话人分离                  | 不支持                                                                                      |
| 模型                        | `whisper-1`、`deepseek-asr`、`deepseek/deepseek-asr`、空值                                  |
| 请求体大小                  | 默认 64 MiB，可调                                                                           |
| 上游上传窗口                | 10 分钟；网关默认 `UPSTREAM_TIMEOUT=12m`，给识别留余量                                      |
| 并发                        | 进程内 `MAX_CONCURRENT`，默认 8；上游单账号并发上限 50                                      |
| 存储                        | 音频只在内存和管道里；不写数据库，不落盘                                                    |
| 计费                        | DeepSeek 按音频时长计费（限时 ¥0.39/小时，以官方为准）；网关不记账                          |

### 返回长什么样

`json`：

```json
{ "text": "你好，世界" }
```

`verbose_json`：

```json
{
  "task": "transcribe",
  "language": null,
  "duration": 3.2,
  "text": "你好，世界",
  "segments": [{ "id": 0, "start": 0, "end": 3.2, "text": "你好，世界" }]
}
```

`srt` 和 `vtt` 都是单条 cue，从 0 到总时长：

```text
1
00:00:00,000 --> 00:00:03,200
你好，世界
```

VTT 的时间格式是 `00:00:03.200`，前面多了 `WEBVTT`。这只是为了让客户端能解析，不是逐句对齐。

### DeepSeek 错误怎么返回

| DeepSeek 返回             | 网关返回 | 说明                                        |
| ------------------------- | -------- | ------------------------------------------- |
| `400`                     | `400`    | `error.code="invalid_audio"`                |
| `413`                     | `413`    | `error.code="audio_too_large"`              |
| `429`                     | `429`    | 带 `Retry-After: 1`                         |
| `503`                     | `502`    | 原状态码写进 `error.message`                |
| `504`                     | `502`    | 原状态码写进 `error.message`                |
| `408`                     | `504`    | 上传超时，`error.code="upstream_timeout"`   |
| 其他 5xx                  | `502`    | `error.code="upstream_error"`               |
| `401` / `403`（透传模式） | 同状态码 | `error.code="invalid_api_key"`              |
| `401` / `403`（默认模式） | `502`    | 服务端 key 的问题，不暴露成客户端的凭据错误 |

网关自己的限流和并发保护也返回 `429`，同样带 `Retry-After`。

## 音频和日志

- 音频会发给 DeepSeek 的 ASR 接口。能不能用，要看你跟 DeepSeek 的协议和合规要求。
- 网关不落盘。上传文件读进内存，ffmpeg 走 stdin/stdout 管道，切片也在内存里做。
- 不用数据库。
- 访问日志只记 `method`、`path`、`status`、耗时、上游 `request_id`。不记音频，不记转写文本，也不记查询参数（包括 `?api_key=`）。
- `/metrics` 只有计数和音频秒数，没有文本，也没有 key。
- 服务端 key 只从环境变量或 flag 读，启动日志不会打印。

## 公网部署

默认配置是给本机用的，别原样放到公网。

- 只监听 `127.0.0.1:8080`。
- 没设 `PROXY_TOKENS`、也没开透传时，转写接口不认证。
- CORS 允许所有来源，浏览器端听写应用可以直接连。
- `/healthz` 和 `/metrics` 不认证。

至少先处理这些：

1. 放到 TLS 反向代理后面，不要直接暴露 8080。
2. 设 `PASSTHROUGH_AUTH=true` 和 `PROXY_TOKENS=...`，让每个客户端用自己的 DeepSeek key；或者用 `PROXY_TOKENS` 保护服务端 key。
3. 确认反代会覆盖 `X-Forwarded-For` 之后再开 `TRUST_PROXY=true`，否则限流可以伪造 IP 绕过。
4. 限制 `MAX_UPLOAD_MB`、`MAX_CONCURRENT`、`PER_IP_RATE_LIMIT`，反代层最好再加一层。
5. 不要把 `?api_key=` 放在会被记录的 URL 里，能用 header 就用 header。
6. 定期换 key，盯着 DeepSeek 用量。
7. `/metrics` 默认公开。不需要就设 `METRICS_ENABLED=false`，或者在反代层限制访问。

限流是进程内的，尽力而为：

- 多副本各算各的。
- DeepSeek 单账号并发上限是 50，所有副本的 `MAX_CONCURRENT` 加起来别超过。
- 网关不会自动重试 429/503，客户端自己按 `Retry-After` 重试。

## 从源码跑

Go 1.24+，ffmpeg / ffprobe 可选。

```bash
go build -o gateway ./cmd/gateway
DEEPSEEK_API_KEY=sk-... ./gateway
```

测试：

```bash
go test ./...
```

本机有 ffmpeg 时，集成测试会多跑一条 webm → WAV 的转码路径；没有就跳过。

### Nix devshell（可选）

仓库里有 `flake.nix`，只给本地开发用，Docker 和 CI 不依赖它：

```bash
nix develop
go test ./...
```

也可以直接构建：

```bash
nix build
./result/bin/gateway --help
```

## 代码结构

```text
cmd/gateway                 # main、配置加载、HTTP server 生命周期
internal/httpapi            # 路由、认证、限流、multipart 解析、响应格式、metrics
internal/provider/deepseek  # DeepSeek ASR 客户端、multipart 组装、上游错误
internal/audio              # 格式探测、WAV 解析/切片、Ogg Opus、ffmpeg/ffprobe
internal/openai             # OpenAI 请求/响应/错误类型
internal/config             # env + flag
```

音频处理顺序：

1. 读 multipart，全程在内存里。
2. 按内容判断 WAV / Ogg Opus。
3. WAV 检查 PCM16、采样率、声道；能用就直接用，或者按 110 秒切。
4. 其他格式先用 ffprobe 取时长，再用 ffmpeg 转 16 kHz 单声道 s16le。
5. 自己写 44 字节 WAV 头，按 110 秒切段。
6. 逐段 POST 到 DeepSeek，拼文本，按 `response_format` 返回。

CI 跑 `go vet ./...`、`go test ./...` 和 Docker build。

## License

MIT。见 [LICENSE](LICENSE)。

---

# English

Put DeepSeek ASR behind OpenAI's `/v1/audio/transcriptions`. Change the client's base URL, give it a key, and keep using the dictation, input-method, or voice-note app you already have.

The gateway handles:

- OpenAI-style multipart transcription requests, including `file`, `model`, and `response_format`
- WAV and Ogg Opus pass-through; other formats are converted to 16 kHz mono WAV with ffmpeg
- Audio longer than 110 seconds is split, transcribed segment by segment, and joined back together
- `json`, `text`, `verbose_json`, `srt`, and `vtt` responses

The upstream endpoint is `POST https://api.deepseek.com/v1/tools/asr`. DeepSeek accepts 16-bit PCM WAV or Ogg Opus only, up to 8 MiB and 120 seconds per file. The gateway handles transcoding and splitting. It returns an error for anything it cannot do instead of pretending it worked.

## Run it

```bash
docker build -t openai-asr-gateway .

docker run --rm \
  -p 127.0.0.1:8080:8080 \
  -e DEEPSEEK_API_KEY=sk-your-deepseek-key \
  openai-asr-gateway

curl -sS http://127.0.0.1:8080/healthz
# ok
```

Or use Compose:

```bash
cp .env.example .env
# edit .env and set DEEPSEEK_API_KEY
docker compose up -d --build
```

By default it listens on `127.0.0.1:8080` and uses the server's `DEEPSEEK_API_KEY` upstream. The Docker image includes ffmpeg. If you run the binary without ffmpeg, it still starts, but only accepts WAV and Ogg Opus.

## Try it with curl

WAV:

```bash
curl -sS http://127.0.0.1:8080/v1/audio/transcriptions \
  -H "Authorization: Bearer local" \
  -F file=@sample.wav \
  -F model=whisper-1
# {"text":"..."}
```

In default mode the client token is not checked, so `Authorization` can be anything. It only matters when `PROXY_TOKENS` or passthrough auth is enabled.

WebM / Opus:

```bash
ffmpeg -i sample.wav -c:a libopus -b:a 32k sample.webm

curl -sS http://127.0.0.1:8080/v1/audio/transcriptions \
  -H "Authorization: Bearer local" \
  -F file=@sample.webm \
  -F model=deepseek-asr \
  -F response_format=verbose_json
```

`response_format` accepts `json` (the default), `text`, `verbose_json`, `srt`, and `vtt`. Add `-F response_format=text` for plain text; the others work the same way.

List models:

```bash
curl -sS http://127.0.0.1:8080/v1/models
# {"data":[{"id":"deepseek-asr","object":"model"}]}
```

`model` can be `whisper-1`, `deepseek-asr`, `deepseek/deepseek-asr`, or empty. All of them go to DeepSeek. Anything else returns `404 model_not_found`.

## Client setup

### Open WebUI

`Admin Settings → Audio → Speech-to-Text`:

- STT Engine: `OpenAI`
- API Base URL: `http://<gateway-host>:8080/v1`
- API Key: anything in default mode, or a `PROXY_TOKENS` value in public mode
- Model: `whisper-1` or `deepseek-asr`

If the client appends `/v1` itself, use `http://<gateway-host>:8080` as the base URL.

### OpenLess custom channel

- Base URL: `http://<gateway-host>:8080/v1`
- API Key: anything in default mode, or a proxy token in public mode
- Model: `whisper-1` or `deepseek-asr`

The request path is fixed at `/v1/audio/transcriptions`; there are no vendor-specific fields.

### Other clients

Any client with an "OpenAI-compatible ASR" setting and a configurable base URL/key works:

```text
Base URL: http://<gateway-host>:8080/v1
API Key:  <anything or a proxy token>
```

## Configuration

Every option is available as an environment variable or a flag. See the full list with:

```bash
./gateway --help
```

| Environment         | Flag                  | Default                    | Description                                                        |
| ------------------- | --------------------- | -------------------------- | ------------------------------------------------------------------ |
| `LISTEN_ADDR`       | `--addr`              | `127.0.0.1:8080`           | Listen address. The Docker image uses `0.0.0.0:8080`               |
| `DEEPSEEK_API_KEY`  | `--deepseek-api-key`  | empty                      | Upstream key for default mode; required unless passthrough is on   |
| `DEEPSEEK_BASE_URL` | `--deepseek-base-url` | `https://api.deepseek.com` | Upstream base URL                                                  |
| `PASSTHROUGH_AUTH`  | `--passthrough-auth`  | `false`                    | Forward the client Bearer token to DeepSeek                        |
| `PROXY_TOKENS`      | `--proxy-tokens`      | empty                      | Comma-separated client token allowlist                             |
| `PER_IP_RATE_LIMIT` | `--per-ip-rate-limit` | `30`                       | Requests per minute per IP; `0` disables                           |
| `MAX_CONCURRENT`    | `--max-concurrent`    | `8`                        | Maximum concurrent transcriptions                                  |
| `MAX_UPLOAD_MB`     | `--max-upload-mb`     | `64`                       | Request body limit in MiB                                          |
| `MAX_AUDIO_SECONDS` | `--max-audio-seconds` | `600`                      | Total audio limit, 1..600 seconds                                  |
| `SEGMENT_SECONDS`   | `--segment-seconds`   | `110`                      | Upstream segment length, 1..120 seconds                            |
| `FFMPEG_PATH`       | `--ffmpeg`            | `ffmpeg`                   | ffmpeg path; empty or missing means no transcoding                 |
| `FFPROBE_PATH`      | `--ffprobe`           | `ffprobe`                  | ffprobe path; missing means built-in WAV/Ogg parsing               |
| `UPSTREAM_TIMEOUT`  | `--upstream-timeout`  | `12m`                      | Whole upstream request timeout                                     |
| `LOG_LEVEL`         | `--log-level`         | `info`                     | `debug`, `info`, `warn`, `error`                                   |
| `TRUST_PROXY`       | `--trust-proxy`       | `false`                    | Trust `X-Forwarded-For` / `X-Real-IP`; only behind a trusted proxy |
| `METRICS_ENABLED`   | `--metrics-enabled`   | `true`                     | Expose `/metrics`                                                  |

`MAX_AUDIO_SECONDS` is capped at 600. `SEGMENT_SECONDS` is capped at 120 and defaults to 110, leaving some room below the upstream limit. ffmpeg and ffprobe are optional; missing tools just disable the related features.

## Authentication

| Mode                           | Configuration                    | Behavior                                                              |
| ------------------------------ | -------------------------------- | --------------------------------------------------------------------- |
| Local default                  | `DEEPSEEK_API_KEY=...`           | Server key is used upstream; clients are not authenticated            |
| Local + allowlist              | default + `PROXY_TOKENS=a,b`     | Clients must present `a` or `b`; upstream still uses the server key   |
| Public passthrough             | `PASSTHROUGH_AUTH=true`          | Client Bearer is forwarded to DeepSeek; missing key returns `401`     |
| Public passthrough + allowlist | passthrough + `PROXY_TOKENS=...` | Client token must be allowlisted and is forwarded as the upstream key |

Tokens can go in a header:

```http
Authorization: Bearer <token>
```

or in a query parameter, which some clients use:

```text
?api_key=<token>
```

Authentication failures use the OpenAI error shape with `code: "invalid_api_key"`.

With no passthrough and no `PROXY_TOKENS`, transcription is unauthenticated. That setup is meant for loopback only. CORS is open to every origin, so a web page in your local browser can call the gateway and spend the server key. See the deployment notes below.

## What it supports

| Item                        | Behavior                                                                                                            |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| Streaming                   | Not supported. `stream=true` returns `400`, `error.code="stream_not_supported"`                                     |
| Translation                 | Not supported. `POST /v1/audio/translations` returns `501`, `error.code="translations_not_supported"`               |
| Timestamps                  | No real timestamps. `verbose_json` has one segment; `srt` / `vtt` have one cue                                      |
| Total audio per request     | Up to 10 minutes; more returns `413`                                                                                |
| Long audio                  | Split at 110 seconds, uploaded sequentially, transcripts joined; any failed segment fails the whole request         |
| Upstream limits             | ≤ 120 seconds and ≤ 8 MiB per segment; the gateway defaults to 110 seconds                                          |
| WAV                         | 16-bit PCM; 8k / 16k / 22.05k / 24k / 32k / 44.1k / 48k; mono or stereo (upstream recognizes the left channel only) |
| Ogg Opus                    | Passed through                                                                                                      |
| Other formats               | Transcoded to 16 kHz mono 16-bit PCM WAV when ffmpeg is available; otherwise `415`                                  |
| Ogg without ffmpeg          | ≤ 110 seconds passes through; longer Ogg needs ffmpeg for splitting, otherwise `415`                                |
| Language                    | Auto-detected by DeepSeek (21 languages); `language` is ignored                                                     |
| `prompt` / `temperature`    | Ignored without error                                                                                               |
| `timestamp_granularities[]` | Ignored without error; no word timestamps                                                                           |
| Diarization                 | Not supported                                                                                                       |
| Models                      | `whisper-1`, `deepseek-asr`, `deepseek/deepseek-asr`, empty                                                         |
| Request size                | 64 MiB by default, configurable                                                                                     |
| Upstream upload window      | 10 minutes; `UPSTREAM_TIMEOUT` defaults to `12m` to leave room for recognition                                      |
| Concurrency                 | `MAX_CONCURRENT` per process, default 8; upstream account limit is 50                                               |
| Storage                     | Audio stays in memory and pipes; no database, no disk                                                               |
| Billing                     | DeepSeek bills by audio duration (currently ¥0.39/hour; check the official price); the gateway does not meter usage |

### Response examples

`json`:

```json
{ "text": "hello world" }
```

`verbose_json`:

```json
{
  "task": "transcribe",
  "language": null,
  "duration": 3.2,
  "text": "hello world",
  "segments": [{ "id": 0, "start": 0, "end": 3.2, "text": "hello world" }]
}
```

`srt` and `vtt` both return one cue from 0 to the total duration:

```text
1
00:00:00,000 --> 00:00:03,200
hello world
```

VTT uses `00:00:03.200` and starts with `WEBVTT`. This only makes the response parseable; it is not sentence-level alignment.

### How DeepSeek errors come back

| DeepSeek                      | Gateway     | Notes                                                          |
| ----------------------------- | ----------- | -------------------------------------------------------------- |
| `400`                         | `400`       | `error.code="invalid_audio"`                                   |
| `413`                         | `413`       | `error.code="audio_too_large"`                                 |
| `429`                         | `429`       | Includes `Retry-After: 1`                                      |
| `503`                         | `502`       | Original status is in `error.message`                          |
| `504`                         | `502`       | Original status is in `error.message`                          |
| `408`                         | `504`       | Upload timeout, `error.code="upstream_timeout"`                |
| Other 5xx                     | `502`       | `error.code="upstream_error"`                                  |
| `401` / `403` in passthrough  | Same status | `error.code="invalid_api_key"`                                 |
| `401` / `403` in default mode | `502`       | Server-key problem is not exposed as a client credential error |

Gateway rate and concurrency limits also return `429` with `Retry-After`.

## Audio and logs

- Audio is sent to DeepSeek's ASR endpoint. Whether that is acceptable depends on your agreement and compliance requirements.
- No audio is written to disk. Uploads stay in memory, ffmpeg uses stdin/stdout pipes, and splitting happens in memory.
- No database.
- Access logs contain only `method`, `path`, `status`, duration, and the upstream `request_id`. They do not contain audio, transcript text, or query parameters (including `?api_key=`).
- `/metrics` has counters and audio seconds only, never text or keys.
- The server key is read from an environment variable or flag and is not printed in startup logs.

## Public deployment

The defaults are for local use. Do not put them on the public internet as-is.

- It listens on `127.0.0.1:8080`.
- With no `PROXY_TOKENS` and no passthrough, transcription is unauthenticated.
- CORS allows every origin so browser dictation apps can connect directly.
- `/healthz` and `/metrics` are unauthenticated.

At minimum:

1. Put it behind a TLS reverse proxy. Do not expose port 8080 directly.
2. Set `PASSTHROUGH_AUTH=true` and `PROXY_TOKENS=...` so each client uses its own DeepSeek key, or use `PROXY_TOKENS` to protect the server key.
3. Enable `TRUST_PROXY=true` only if the reverse proxy overwrites `X-Forwarded-For`; otherwise rate limits can be bypassed with spoofed IPs.
4. Bound `MAX_UPLOAD_MB`, `MAX_CONCURRENT`, and `PER_IP_RATE_LIMIT`; add another rate limit at the proxy.
5. Avoid `?api_key=` in URLs that get logged; prefer `Authorization`.
6. Rotate keys and monitor DeepSeek usage.
7. `/metrics` is public by default. Set `METRICS_ENABLED=false` or restrict it at the proxy if you do not need it.

Rate limiting is in-process and best-effort:

- Multiple replicas count independently.
- The DeepSeek account concurrency limit is 50. Keep the sum of `MAX_CONCURRENT` across replicas within that.
- The gateway does not retry 429/503 automatically. Clients should honor `Retry-After`.

## Run from source

Go 1.24+. ffmpeg / ffprobe are optional.

```bash
go build -o gateway ./cmd/gateway
DEEPSEEK_API_KEY=sk-... ./gateway
```

Tests:

```bash
go test ./...
```

If ffmpeg is installed, the integration suite also exercises the webm → WAV path; otherwise that test is skipped.

### Optional Nix devshell

The repository includes a `flake.nix` for local development. Docker and CI do not depend on it.

```bash
nix develop
go test ./...
```

Or build it:

```bash
nix build
./result/bin/gateway --help
```

## Layout

```text
cmd/gateway                 # main, config, server lifecycle
internal/httpapi            # routes, auth, limits, multipart, formats, metrics
internal/provider/deepseek  # DeepSeek ASR client, multipart, upstream errors
internal/audio              # sniffing, WAV parsing/splitting, Ogg Opus, ffmpeg/ffprobe
internal/openai             # OpenAI request/response/error types
internal/config             # env + flags
```

Audio pipeline:

1. Read multipart in memory.
2. Sniff WAV / Ogg Opus from the content.
3. Validate WAV PCM16, sample rate, and channels; pass it through or split at 110 seconds.
4. For other formats, probe duration with ffprobe and transcode to 16 kHz mono s16le with ffmpeg.
5. Write a 44-byte WAV header yourself and split at 110 seconds.
6. POST each segment to DeepSeek, join the text, and emit the requested response format.

CI runs `go vet ./...`, `go test ./...`, and a Docker build.

## License

MIT. See [LICENSE](LICENSE).
