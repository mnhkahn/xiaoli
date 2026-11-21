# Xiaoli Server on Fly.io

This directory deploys a Go-only Xiaoli device/admin backend to Fly.io.

The container runs a single Go process on port `8080`:

- `https://<app>.fly.dev/xiaozhi/ota/` issues the board WebSocket config
- `wss://<app>.fly.dev/xiaozhi/v1/` accepts the board WebSocket connection and MCP calls
- `https://<app>.fly.dev/lark/events` accepts Lark message events when `LARK_APP_ID` and `LARK_APP_TOKEN` are configured
- `https://<app>.fly.dev/mcp/vision/snapshot` and `/mcp/vision/stream/frame` receive camera uploads
- `https://<app>.fly.dev/admin` serves the Admin console
- Voice chat receives board Opus audio, runs ASR, streams short LLM sentences to TTS, and sends Opus frames over the existing WebSocket connection. The voice path keeps two recent turns and exposes only the board's status, volume, screen, and camera tools. Set `XIAOLI_VOICE_LLM_MODEL` to a configured model ID to choose a voice-only model; WeChat and Feishu keep the full Agent.
- Admin text playback uses the same Go TTS/playback path

## First Deploy

Install and log in:

```bash
brew install flyctl
fly auth login
```

Create the app once:

```bash
fly apps create xiaoli-server
```

If you change the app name, update `app` and `PUBLIC_BASE_URL` in `server/fly.toml`.

Set required model secrets. For the current defaults, the minimum useful set is:

```bash
fly secrets set NVIDIA_API_KEY=your_nvidia_key
fly secrets set OPENROUTER_API_KEY=your_openrouter_key
fly secrets set SILICONFLOW_API_KEY=your_siliconflow_key
fly secrets set SERVER_AUTH_KEY=$(openssl rand -hex 32)
fly secrets set ADMIN_SESSION_SECRET=$(openssl rand -hex 32)
fly secrets set LOGTO_APP_SECRET=your_logto_app_secret
fly secrets set LARK_BOT_WEBHOOK_URL=your_lark_webhook LARK_APP_ID=your_lark_app_id LARK_APP_TOKEN=your_lark_app_token
```

Server authentication is enabled by default. OTA is left reachable so legacy
ESP32 devices can check updates and fetch the current WebSocket URL.
`ALLOWED_DEVICE_IDS` is only the legacy ESP32 allowlist; keep
`SERVER_AUTH_KEY` as a Fly secret and rotate it if it is ever exposed.

The admin console and device protocol are implemented in Go. Logto is the only
login path. Configure Logto with callback URL:

```text
https://xiaoli-server.fly.dev/admin/callback
```

and post-logout redirect URL:

```text
https://xiaoli-server.fly.dev/admin
```

Rotate the Logto app secret if it is ever exposed.

## Android 手机扫码配对

已登录 Logto 的管理员可创建一次性配对码：

```bash
curl -X POST --cookie "xiaoli_admin_session=..." \
  https://xiaoli-server.fly.dev/admin/api/device-pairings
```

响应中的 `qr_payload`（`pair_url` 与 5 分钟有效的 `code`）直接编码为二维码；管理台的“添加设备”按钮会显示本地生成的 `qr_image`。Android 应用扫描后向 `pair_url` 提交 `code`、`device_id`、`device_name` 和 `device_kind=android`；服务端返回手机 HTTP API 的配对 token。为兼容现有客户端，token 仍放在 `websocket.token` 字段中，但不再返回 WebSocket URL，也不授权设备 WebSocket 或旧相机接口。

Android 设备凭证以 token 哈希持久化到 `/data/paired_devices.json`，并关联到创建配对码的 Logto `sub`。它们不需要加入 `ALLOWED_DEVICE_IDS`，且不会使用 ESP32 的全局 `SERVER_AUTH_KEY`。现有 ESP32 保持原有静态白名单和全局 token 流程不变。

Continuous deployment is handled by `.github/workflows/fly-deploy.yml`: a push
to `main` that changes server files builds and deploys the service. The
workflow resolves the newest stable `cyeam-cli` Git tag and passes it as
`CYEAM_VERSION`, so Docker reuses the cyeam download layer until a new release
is published. The Docker build context is the repository root because both
Server and TUI share the root `internal` package.

`XIAOLI_SKILLS` defaults to floating installs such as `mnhkahn/cyeam-cli`.
The workflow uses the commit SHA to refresh the skill install layer without
invalidating the separately cached cyeam binary.

Check health:

```bash
curl https://xiaoli-server.fly.dev/health
curl https://xiaoli-server.fly.dev/xiaozhi/ota/
```

管理台的设备与通道列表同时包含当前账号已配对的 Android 手机和既有 WebSocket 设备。手机不需要建立旧 WebSocket 连接；名称、在线/离线和本次服务运行期间的最近活动时间来自已认证的 HTTP/SSE 请求。断开后仍保留配对记录，服务重启后在线状态重新确认。手机不显示远程 MCP/视频控制能力。

## Local TUI

The local terminal UI has moved to `../tui`. See `../tui/README.md` for installation and usage.

## Firmware OTA URL

After the Fly app is deployed, rebuild the firmware with:

```text
CONFIG_OTA_URL="https://xiaoli-server.fly.dev/xiaozhi/ota/"
```

Then flash the board.

## Configuration

Important environment variables:

- `PUBLIC_BASE_URL`: public HTTPS base URL, for example `https://xiaoli-server.fly.dev`
- `ENABLE_SERVER_AUTH`: default `true`; OTA issues WebSocket tokens and the WebSocket server verifies them
- `ALLOWED_DEVICE_IDS`: comma-separated device IDs allowed through Nginx for WebSocket and vision requests
- Android devices created through `/admin/api/device-pairings` are dynamically authorized and do not belong in `ALLOWED_DEVICE_IDS`
- `SERVER_AUTH_KEY`: signing key for WebSocket and vision tokens; set as a secret
- `SERVER_AUTH_ALLOWED_DEVICE_IDS`: optional upstream bypass list; normally leave empty so token verification is not bypassed
- `XIAOLI_ADMIN_ENABLED`: enables the admin console when `true`
- `XIAOLI_ADMIN_PORT`: Go server port; default `8080` on Fly
- `XIAOLI_DIRECT_DEVICE_SERVER`: when `true`, Admin controls the board directly through Go instead of the old bridge
- `ADMIN_SESSION_SECRET`: signing key for admin cookies; set as a secret
- `LOGTO_ENDPOINT`: Logto tenant endpoint, for example `https://fpilyb.logto.app/`
- `LOGTO_APP_ID`: Logto application ID
- `LOGTO_APP_SECRET`: Logto application secret; set as a secret
- `ADMIN_ALLOWED_USERS`: optional comma-separated Logto sub/email/username/name allowlist; `*` allows all authenticated users
- `LARK_BOT_WEBHOOK_URL`: custom bot webhook URL; set as a secret
- `LARK_APP_ID`: Lark app ID; when set together with `LARK_APP_TOKEN`, enables `/lark/events`
- `LARK_APP_TOKEN`: Lark app token used as the app credential for tenant access tokens; set as a secret
Model and MCP settings:

- `settings.json`: stores non-secret model endpoints, model names, `/model` options, ASR/Vision/TTS settings, and MCP server URLs. Each model option can set `max_tokens` (default 180) and `api_key_env` to reference a Fly secret.
- `AGENT.md`: stores the default agent prompt. Optional `SOUL.md` is appended when present.
- `SILICONFLOW_API_KEY`: secret used by the default settings via `api_key_env`.
- Other provider keys, such as `NVIDIA_API_KEY`, `OPENROUTER_API_KEY` or `OPENAI_API_KEY`, can be referenced from `settings.json` with `api_key_env`.

Set `a2a.profiles.geek-news.ranking_mode` to `chat` (the default and current
setting) or `jev`. Chat mode uses the profile's `model`, or the default chat
model when empty, to return an ordered list of IDs; it never calls Jev. Ranking
uses importance (40%), usefulness (35%), and information content (25%), without
considering publication time. Model failures retain source order.

In `jev` mode, the `geek-news` pipeline reads `decision_model` (currently `typesafe/jev-1.13`)
and `api_key_env` from `model_catalog.providers.openrouter` in `settings.json`
to score news through OpenRouter's Decisions API, independently of the
translation model. The decision model is not added to the chat model list. Original titles and descriptions (up to 1,000 and 8,000
characters respectively) are scored on importance (40%), usefulness (35%), and
information content (25%), with five defined levels per dimension. Publication
time is not a ranking factor. Each tab is sorted independently; ties retain
source order. Missing model configuration or credentials, invalid scores, or request failures preserve
the entire tab's source order. Scoring uses at most four concurrent requests and
a 60-second budget per tab. Per-item scores are recorded in the server log.
- The Docker image copies `settings.json` and `AGENT.md` to `/opt/xiaoli/`, alongside `/opt/xiaoli/skills`.

Skill support:

- The Docker image installs every skill from build arg `XIAOLI_SKILLS` into `/opt/xiaoli/skills`; default is `mnhkahn/cyeam-cli`, which currently contributes multiple skills such as `cyeam-cli`, `live-broadcast`, `holiday`, `mo`, `roadbook`, and related cyeam workflows.
- Executable files under each skill's `bin/` directory are copied to `/usr/local/bin`. The image also installs the `cyeam` binary for `cyeam-cli` if the skill package does not include one.
- `XIAOLI_SKILL_ROOTS`: comma-separated skill roots; default `/opt/xiaoli/skills`.
- `XIAOLI_AGENTS_DIR`: optional persistent `.agents` directory. When set, startup initializes its `skills` directory from `/opt/xiaoli/skills` if empty and links the current user's `~/.agents` to it. Fly uses `/data/.agents` so `cyeam update` survives machine replacement.
- `XIAOLI_ENABLED_SKILLS`: comma-separated allowlist; default `*` enables every indexed skill.
- `XIAOLI_SKILL_MAX_BYTES`: maximum bytes per loaded `SKILL.md`; default `65536`.
- `XIAOLI_SKILL_EXEC_TIMEOUT_SECONDS`: maximum runtime for a skill CLI invocation; default `8`.
- `XIAOLI_SKILL_EXEC_MAX_OUTPUT_BYTES`: maximum captured stdout bytes; default `262144`.
- `XIAOLI_SKILL_EXEC_GLOBAL_BIN_DIRS`: comma-separated global executable allowlist; default `/usr/local/bin`.
- At startup the server indexes only Skill frontmatter. During an agent run, Eino exposes a `skill` tool; the model calls it with a skill name to lazily load the full `SKILL.md`.

Use `fly secrets set` for keys. Do not commit real keys.

## Memory（用户记忆）

Xiaoli 是单用户系统。记忆存储在 Redis，每轮对话自动加载。

两种作用域（LLM 工具的 `scope` 参数可选，默认 `global`）：

| 作用域 | Redis Key | 说明 |
|--------|-----------|------|
| `global` | `{prefix}memory:global` | 全局共享。不区分频道和用户，所有设备/频道共享同一份记忆 |
| `channel` | `{prefix}memory:{channel}:{user}` | 频道内独立。比如 Lark 和 ESP32 的记忆不互通 |

**关键假设**：系统是单人使用的，`global` 没有全局用户 ID。如果将来需要多用户隔离，需引入全局用户标识（如 Logto sub）。

## Cron 定时任务

Cron 任务配置在 `settings.json` 的 `"cron"` 字段，不再是环境变量。支持两种触发器：

- **interval 型**（`every` + 可选 `start_hour`/`end_hour` 时间窗，`end_minute` 指定结束分钟，默认 0；结束时刻不包含在时间窗内）
- **固定时间型**（`at_hour` + `at_minute`，必须成对出现）

示例：

```json
"cron": {
  "morning_greeting": {
    "enabled": true,
    "trigger": { "at_hour": 8, "at_minute": 0, "timezone": "Asia/Shanghai" },
    "agent": { "name": "dispatch_agent", "mode": "react", "max_steps": 4, "timeout": "120s" },
    "metadata": { "text": "早上好。" }
  }
}
```

斜杠命令：`/cron list` 查看定时任务，`/cron run <任务ID>` 立即执行。

## MCP 外部服务

`settings.json` 的 `"mcp_servers"` 支持 `api_key_env` 字段引用环境变量中的 API key：

```json
{
  "name": "AMap",
  "url": "https://mcp.amap.com/mcp",
  "api_key_env": "AMAP_API_KEY"
}
```

Key 由 MCP 客户端在请求时静默注入 URL query 参数，不进入日志。`api_key_env` 非空但未配置时跳过该服务。

配置方式：

```bash
fly secrets set AMAP_API_KEY=你的高德APIKey
```


## Android 手机智能体

新增 `/mobile/v1/` 作为独立 Android 智能体通道，使用现有 `/xiaozhi/pair` 配对凭证；不改变微信、飞书与精简设备语音入口。手机会话、消息去重和图片保存到 `DataDir/mobile`。模型流式正文与可选 reasoning 分开发送，问题和权限卡片通过服务端验证后继续执行。手机不能访问其他设备或其他通道的会话。

端点：`capabilities`、`sessions`、`sessions/:id`、`sessions/:id/messages`（图文 multipart）、`sessions/:id/reply`、`sessions/:id/cancel`、`sessions/:id/events`（SSE）、`media/:id`、`transcribe`（Ogg Opus）。所有端点都需要 `Device-Id` 和 Bearer 设备 token；不要把管理员 Cookie 或服务端签名密钥交给客户端。

SSE 首次连接或重连先发权威 `snapshot`，再发 `delta` / `progress`；网络断开不会重新执行用户请求。同一会话串行执行，request_id 持久化去重，服务重启不重放在途操作。录音复用服务端 ASR，图片复用 Vision 与最近图片工具；生成的本地图片复制成会话私有媒体，支持历史查看。模型上下文保留时长仍遵循既有存储配置。

回归：`go test ./...`（server 目录）、`go test ./internal/agent/... ./internal/event/...`（仓库根目录）、`go test -race ./internal/admin -run 'Test(Mobile|Lark|Wechat)'`（server）。

手机可通过 `PATCH /mobile/v1/sessions/:id` 提交 `{ "model": "模型配置 ID" }`，仅影响当前会话；空字符串恢复全局默认。指定模型时，图片直接以多模态内容发送至该模型，绕过通用 Vision 摘要，不改变微信/飞书的模型。线上若存在 `/data/settings.json`，它优先于镜像配置；增加模型时应合并对应 option，不覆盖已有配置。

若完整镜像构建被上游 Skill 分发故障阻塞，可用 `server/Dockerfile.mobile` 从固定摘要的已验证运行镜像构建功能更新，保留既有 CLI、Skill 和动态库，只替换 Go 程序与镜像配置。待上游恢复后使用常规 Dockerfile 更新运行依赖。

`GET /mobile/v1/models` 将 `/ai/models` 同源的 cyeam 免费目录与本服务已配置模型求交集，只返回公开模型信息，过滤未配置凭证的平台及非聊天专用模型。使用 5 分钟缓存和目录的离线回退；手机可搜索、刷新和按会话选择，不修改其他通道默认模型。

## Home Assistant 设备控制

设置 `XIAOLI_HA_URL` 和 `XIAOLI_HA_TOKEN`，重启服务后，普通聊天 Agent 会自动获得三个内置工具，Android 客户端沿用现有工具调用协议，无需更新 APK。TUI 也支持这两个环境变量，或从本机 `secrets.json` 读取同名配置。两项配置缺少任一项时不注册工具。

- `ha_devices({"query":"客厅"})`：按名称、房间、类型或 ID 筛选物理设备，返回品牌、型号、实体类型、状态及属性；没有物理设备的实体单独列出，实体的房间优先于设备房间。
- `ha_commands({"entity_id":"light.living_room"})`：返回该实体可用的 `domain.service` 和参数 schema。也可以只传 `device_id` 查询设备下所有实体。根据 HA 服务的 target、supported_features 和属性过滤命令及参数；只读传感器没有控制操作。
- `ha_control({"entity_id":"light.living_room","command":"light.turn_on","data":{"brightness_pct":40}})`：操作单个实际存在且可用的实体，检查操作、参数、必填字段及简单数值范围，再调用服务并回读状态。实体 ID 必须来自前两个工具，不能按示例猜测。

例如可对 Agent 说“列出客厅的设备”“这台投影仪支持哪些操作”“把客厅灯调到 40%”。名称有歧义时先查清实体，再控制。HA 实体域（如 `light`、`climate`、`sensor`）作为设备类型，一个物理设备可以有多个类型。

你的入口可配置为：

```sh
export XIAOLI_HA_URL='https://sword-calls-webcams-logos.trycloudflare.com'
# XIAOLI_HA_TOKEN 使用 HA 用户资料页生成的长期访问令牌，由运行环境注入。
```

工具只连接服务端配置的地址，通过 `/api/websocket` 认证及读取设备/实体/房间注册表、状态和服务描述，不接受模型提供的 URL 或令牌。`?external_auth=1` 是前端参数，不能代替 API 认证；连接时会移除查询参数。Cloudflare 临时隧道地址变化后需要更新配置并重启。HA 的实体权限仍由令牌所属用户决定。

控制只允许精确实体目标，`data` 不允许包含 `entity_id`、`device_id`、`area_id`、`label_id` 或 `target`。仅公布可匹配的实体服务和字段；无法识别的 target/filter 约束保守地视为不支持，最终参数验证仍由 HA 执行。自定义集成跨域服务需要显式匹配该实体域的 target。公共 A2A、自动文本生成及子 Agent 不暴露家庭控制工具。

返回 `accepted: true` 仅表示 HA 服务调用成功；`observed_state` 是调用后的即时状态，设备可能稍后才更新。`physical_effect_confirmed` 固定为 false，不把逻辑状态当作物理动作的证明。回读失败时保留 accepted 并返回 `state_readback_error`；控制调用断线/超时时结果可能未知，不自动重试。HA 认证令牌不进入工具 schema、参数或输出，错误不转发 HA 的原始消息。

本地协议测试：

```sh
go test ./internal/agent/tool/builtin -run TestHA -count=1
go test ./internal/agent/runtime -run TestHomeAssistant -count=1
(cd server && go test ./internal/admin -run TestHomeAssistant -count=1)
```

真实 HA 联调可显式启用：设置运行环境中的 `XIAOLI_HA_URL`、`XIAOLI_HA_TOKEN` 后，在仓库根目录运行 `XIAOLI_HA_LIVE_TEST=1 go test ./internal/agent/tool/builtin -run '^TestHALiveReadOnly$' -v -count=1`。这会读取实际设备和命令，不执行控制。另可运行 `XIAOLI_HA_LIVE_CONTROL=1 go test ./internal/agent/tool/builtin -run '^TestHALiveHelperControl$' -v -count=1`，使用新建的临时 `input_boolean` 验证开/关与状态回读，并自动删除及核实清理；需要 HA 管理员令牌。两个测试默认跳过，不读取本机令牌文件，也不输出凭证。
