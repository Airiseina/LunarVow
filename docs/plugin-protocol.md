# 外部插件协议 v2.1 与纯 Go SDK 规范

> **状态说明**：插件平台v2.1已实现；迁移38已接通profile_write原生NapCat执行队列，详见第9节。chat_tool仍只保留能力常量。

外部插件部署在独立仓库和进程/容器。云端只提供注册、配置、动作队列、目标策略、图文转发、见闻大脑总结与回执，不执行插件代码或宿主机命令。内置编译期插件继续使用原 `sdk/plugin.go`。业务容器一律通过通用插件协议接入，不在主程序内硬编码具体业务采集器。

---

## 1. 接入与认证

管理员在「插件管理 → 接入新插件」选择：

- **pull**：适用于本地电脑/NAT（**无需部署 FRP 内网穿透**）。填写 ID、名称及可选仓库地址，保存一次性返回的 `plugin_token`。插件启动注册，此后每隔不超过 30 秒心跳，获得最新配置和待执行动作。
- **http**：填写服务根地址和可选服务 Bearer Token。云端读取 `{endpoint_url}/manifest`，据此识别 ID、Schema 和操作。支持 Docker 内网 HTTP、URL 路径前缀及 Query 参数。配置与操作由云端直接发送到插件 HTTP 服务。

管理员接口沿用 Cookie/Basic + CSRF。插件接口仅接受 `Authorization: Bearer <plugin_token>`；Token 的 SHA-256 存入 `external_plugins.token_hash`，每个 Token 只授权一个插件，不能访问管理员配置或其他插件。查询/请求中提供的 `plugin_id` 必须与 Token 绑定 ID 相同。Token 可在面板轮换，旧 Token 立即失效。

HTTP 服务的可选**出站服务 Token**与入站 Plugin Token 分开，保存在数据库 `endpoint_token` 中；管理列表、推送历史和日志均不返回该值。

独立插件建议采用以下环境变量（均为示例占位，无真实凭据）：

```text
LUNARVOW_BASE_URL=https://bot.example.com
LUNARVOW_PLUGIN_ID=daily-report
LUNARVOW_PLUGIN_TOKEN=<面板生成的一次性 Token>
```

---

## 2. Manifest 与通用 Schema

```json
{
  "plugin_id": "daily-report",
  "name": "每日资讯",
  "version": "2.0.0",
  "description": "在独立容器收集和整理公开资讯",
  "repo_url": "https://example.com/plugins/daily-report",
  "capabilities": ["push_forward"],
  "fulfills": ["daily_report"],
  "config_schema": {
    "topics": {"type":"list", "item_type":"string", "title":"关注主题", "default":["科技","游戏"]},
    "push_times": {"type":"list", "item_type":"time", "title":"推送时间", "default":["08:00","20:00"]},
    "fetch_at": {"type":"time", "title":"抓取时间（北京时间）", "default":"07:30"},
    "report_at": {"type":"time", "title":"汇报时间（北京时间）", "default":"08:00"},
    "count": {"type":"int", "title":"条数", "min":1, "max":20, "default":8},
    "temperature": {"type":"float", "default":0.5, "min":0, "max":2},
    "images": {"type":"bool", "title":"配图", "default":true},
    "format": {"type":"select", "options":["short","full"], "default":"short"},
    "model_provider": {"type":"string", "special":"select_provider", "default":""},
    "api_key": {"type":"secret", "title":"外部服务密钥", "default":""},
    "sources": {"type":"list", "item_type":"object", "title":"信源", "default":[], "items":{
      "name":{"type":"string", "default":""},
      "url":{"type":"string", "default":""},
      "enabled":{"type":"bool", "default":true}
    }},
    "summary": {"type":"object", "items":{"language":{"type":"string", "default":"中文"}}}
  },
  "actions":[{"id":"refresh", "label":"立即抓取", "description":"执行一次采集与整理"}]
}
```

* 当前已支持字段类型：`string/text/int/float/bool/time/select/secret/list/object`，可附 `title/hint/default/options/min/max/items/item_type/special/order/group`。
* `list<time>` 的每项使用时间输入框（`HH:MM`），新增项默认 `08:00`；对象内无显式默认值的 `time` 字段同样默认 `08:00`。
* 每次注册仅补齐缺失默认值，已有 `false`、`0`、空字符串、空数组及显式 `null` 均保留（显式 null 校验报错，不补默认值）。`special: select_provider` 只向管理员展示已配置服务商名称，不向插件下发主程序 Provider 密钥。
* `fulfills` 是可选字符串数组，仅作为插件声明的扩展元数据注册、存储与读取，不触发主程序业务表写入或专属调度。
* 接入时插件 ID 与现有外部插件或内置插件冲突均返回 HTTP 409。

---

## 3. 插件接口 `/api/plugins/v1`（当前已实现）

所有响应均为 JSON，以下接口均要求插件 Bearer Token，无需管理员账号或 CSRF。

| 方法与路径 | 请求 | 响应 |
| --- | --- | --- |
| `POST /register` | Manifest，可直接提交或放入 `manifest` 字段 | `plugin_id, enabled, config_version, config_values, granted_capabilities` |
| `POST /heartbeat` | 可选 `plugin_id, status, summary, recent_logs` | 上述配置快照，以及 `pending_commands` |
| `POST /commands/:cid/finish` | `state: completed/failed, result` | `saved: true` |
| `POST /push` | 通用图文推送 | `run_id, state, duplicate, delivery_report` |
| `GET /runs` | 可选与 Token 相同的 `plugin_id` 查询参数 | `runs`，最近 20 次记录 |

* 启动时注册，常驻时每 30 秒心跳。插件收到 `enabled=false` 时跳过后续业务执行和推送，继续轻量心跳以获知重新启用。配置版本改变后替换本地配置快照，无需重启云端。
* `pending_commands` 领取时数据库从 `queued` 原子转为 `running`，同一条动作不会被并发心跳重复领取；插件应记录已执行命令 ID，避免本地重启重复副作用。

---

## 4. 通用图文推送（`push_forward`）

```json
{
  "idempotency_key":"daily-report:2026-12-04",
  "trigger_kind":"scheduled",
  "title":"今日公开资讯",
  "item_count":1,
  "nodes":[{"name":"每日资讯","text":"标题、摘要与来源链接","images":["http://media:8888/image.gif"]}],
  "fallback_text":"精简文本",
  "summary_json":{"title":"今日公开资讯","items":[{"title":"新闻标题","summary":"纯文本摘要"}]}
}
```

* Body 最多 16 MiB，图片最多 15 张，单张 base64 解码后不超过 2 MiB。支持无内嵌凭据的 HTTP(S) 或 `base64://` 图片。启用 SeaweedFS 时内联图事务外托管到 `plugins/` 目录，否则保留 base64。归档只存纯文本 `summary_json`，不得放图片体。
* 发送目标为必选管理员与该插件已启用的额外目标；负分、禁用群和非好友策略仍在 Go 层校验，不写聊天轨迹、好感度、主动疲劳或 RSI。
* 同一 source/插件下非空幂等键只创建一个 run，初次与重复均返回 200 并通过 `duplicate` 区分；合并转发按 3200 字符 / 9000 UTF-8 字节 / 14 节点 / 6 图分包，协议拒绝递归二分至单节点后才降级文本。

---

## 5. HTTP 插件服务契约

| 云端调用 | 插件行为 |
| --- | --- |
| `GET /manifest` | 返回 Manifest JSON |
| `PUT /config` | 接收 `enabled, config_version, config_values`，保存快照并返回成功状态 |
| `POST /actions/:actionId` | 接收 `command_id, payload`，返回 `{state:"completed"或"failed", result:"简要结果"}` |

以上 HTTP 调用均发生在数据库事务外，设有独立 15 秒上限。

---

## 6. 管理员控制面

| 接口 | 用途 |
| --- | --- |
| `POST /api/admin/plugins` | 创建 `pull` 槽位或探测 `http` 服务，返回一次性 Token |
| `POST /api/admin/plugins/:id/token` | 轮换 Token |
| `PUT /api/admin/plugins/:id/config` | 校验并保存动态配置 |
| `POST /api/admin/plugins/:id/actions/:actionId` | 下发动作，返回 `command_id` |
| `GET /api/admin/plugins/:id/commands` | 最近命令及回执 |

旧 `/api/admin/plugins/register` 与逐插件 `/push` 保留管理员认证兼容。新插件应使用独立 Token 和 `/api/plugins/v1`。

---

## 7. 协议 v2.1 与纯 Go SDK（迁移 36）

SDK 已作为纯标准库嵌套模块 `lunarvow/sdk/external` 实现；外部业务采集器仍在独立仓库开发。

### 7.1 纯标准库 Go 插件 SDK（`sdk/external`）
* **零第三方依赖**：仅依赖 Go 标准库，独立插件仓库可直接引入而不拉入主仓框架依赖。
* **强类型 Manifest & Schema Builder**：直接用 Go 结构体声明字段（含 `text`、`order`、`group`）与 4 种能力常量（`CapPushForward` / `CapLifeFeed` / `CapProfileWrite` / `CapChatTool`）。
* **双模式 `Runner`**：
  * `pull` 模式：`runner.Run(ctx)` 自动封装启动注册、30 秒心跳、配置版本热更新回调、命令领取与本地幂等去重、结果回报、指数退避重连与优雅停机；
  * `http` 模式：`runner.Handler()` 直接暴露标准 `http.Handler` 与 Bearer Token 鉴权中间件。
* **开箱即用脱敏环形日志器（`RingLogHandler`）**：对接标准库 `log/slog`，内存保留最近 15 行脱敏 `INFO/WARN/ERROR` 日志，心跳时自动装入 `recent_logs` 上报。
* **云端能力强类型客户端**：提供 `Push(...)`、`ReportLifeFeed(...)`、`RequestProfileAction(...)` 与 `HasCapability(cap)`，插件彻底无需维护任何 LLM API Key。

### 7.2 SchemaForm 与校验增强
* `PluginField` 新增 `type: "text"`（多行文本）、`order`（数值升序排序，消除 `jsonb` 键序漂移）、`group`（按组渲染折叠卡片）；
* `list<object>` 每一项可折叠展开（标题自动取 `item.name || item.title || '第 N 项'`，新增项及报错项自动展开）；
* 修复 `<input type="number">` 清空回弹 `0`；
* `PUT /api/admin/plugins/:id/config` 校验失败时除 `error` 摘要外，同步返回结构化 `field_errors`（支持 `sources[0].url` 嵌套路径），前端对应字段直接标红。

### 7.3 轻量化可观测性（心跳上报日志）
* `POST /api/plugins/v1/heartbeat` 新增可选字段 `recent_logs?: string[]`：
  * 省略（`nil`）时保留上次日志不覆盖；
  * 传入时云端裁剪为最多 **15 行**、每行 ≤300 字符并经 `trace` 脱敏，存入 `external_plugins.recent_logs`；
  * 管理面板插件详情抽屉新增「最近运行日志」折叠区，排错无需登录宿主机翻 `docker logs`。

### 7.4 4 种 Scoped Token 细粒度授权（声明与实授分离）
* 数据库区分 `capabilities`（插件 Manifest 声明，展示用）与 `granted_capabilities`（管理员在接入与详情抽屉勾选授予，**`/register` 永远不可覆盖**，存量插件迁移默认回填 `["push_forward"]`）。注册与心跳响应同步返回 `granted_capabilities`。

| 能力标识 | 对应云端接口 | 适用场景与边界 |
| --- | --- | --- |
| `push_forward` *(已有)* | `POST /api/plugins/v1/push` | 简报类图文合并转发卡片（不入聊天轨迹、好感度与记忆） |
| `life_feed` *(迁移 36 新增)* | `POST /api/plugins/v1/life-feed` | **免插件模型 Key 的核心通道**：上报本地采集的原始素材（B 站视频信息/字幕/弹幕、追番、听歌等）或高优外部事件；云端大脑复用已绑定模型与激活人设统一总结入 `bot_life_feeds`，高价值条目晋升至 `bot_self` 记忆，`trigger_event` 本期只保存，第二期才接入私聊/群聊事件唤醒 |
| `profile_write` *(迁移 38 启用)* | `POST /api/plugins/v1/profile-actions` | 请求执行换头像 / 改个签 / 发 QQ 空间说说，全部收口到云端纯 NapCat 4.18.42 频控与双独立风控熔断器 |
| `chat_tool` *(远期预留)* | `http` 插件只读工具调用 | 声明只读查询工具（如查番剧排期/游戏在线人数），走强隔离 Worker、5 秒超时，精简摘录交回主聊天 Turn |

### 7.5 见闻接入与管理

`POST /api/plugins/v1/life-feed` 要求管理员实授 `life_feed`，body 最多 4 MiB。文本剔除控制字符并按 UTF-8 边界截至 16 KiB（不拒绝长文本），图片最多 6 张，复用 push 的 HTTP(S)/base64 校验及事务外 SeaweedFS `plugins/` 托管。关闭插件或见闻配置返回 409，未授权返回 403。单条请求示例：

```json
{"idempotency_key":"video:123","kind":"video","title":"公开见闻","url":"https://example.com/video","text":"字幕与简介","meta":{"duration":321},"images":[],"trigger_event":false}
```

首次及重复均返回 `202 {"feed_id":123,"duplicate":false}`（重复为 true）。幂等范围为 source/plugin/origin/非空键；HTTP 不等待模型。kind 支持 video/anime/music/article/event/other；非空幂等键最多128字节且不含控制字符。

scheduler 每 30 秒领取一条，SQL 租约 3 分钟，整体并发 1；每次尝试计入小时配额，最多尝试 3 次。summary 角色使用现有 `purpose=memory`；绑定 vision 且有图时先生成画面描述（purpose=vision）。模型请求在事务外，输入激活人设及最近十条 bot_self 标题。低于 4 分丢弃；达到配置门槛且 memory_worthy 时版本替换写入 `subject=bot_self,visibility=BOT_PUBLIC,visibility_level=chat_shareable,thread_id=NULL,admin_curated=false,external_allowed=true,source_event_id=NULL`。不自动写管理员知识库。当前发言人仍须 ≥60 分才能召回，群聊继续 SQL 过滤 chat_shareable。

| 管理接口（Cookie/Basic + CSRF） | 请求 / 响应 |
| --- | --- |
| `GET /api/admin/plugins/:id` | 插件配置/声明/授权/最近日志，endpoint_token 不返回 |
| `PUT /api/admin/plugins/:id/capabilities` | `{"granted":["push_forward","life_feed"]}`，立即生效并写审计 |
| `POST /api/admin/plugins` | 可选 `granted_capabilities` 数组，省略时只授 push_forward，显式 [] 不授权 |
| `GET /api/admin/life-feeds` | `{config,feeds}`，最近 100 条含原文详情 |
| `PUT /api/admin/life-feeds/config` | `{"enabled":true,"promote_threshold":7,"hourly_summary_limit":20,"raw_retention_days":14}` |
| `POST /api/admin/life-feeds/:id/retry` | 重新总结，重置尝试次数；总结中返回 400 |
| `POST /api/admin/life-feeds/:id/discard` | 丢弃见闻，不撤回已晋升记忆 |
| `POST /api/admin/life-feeds/:id/promote` | 手动生成 Markdown 经现有 library 切片入库，返回 `{artifact_id}` |

每日清理 ready/discarded 且创建超过保留天数的 raw_text/raw_meta，摘要与感受保留。全部配置通过面板热调，无新增环境变量。

配置校验失败返回 `400 {"error":"配置校验失败","field_errors":[{"path":"sources[0].url","message":"类型或范围无效"}]}`。数字清空时编辑态保留空串，保存递归转 null，错误字段标红并展开分组/数组项。日志传 [] 清空，省略或 null 保留；最多15行、每行300 rune，脱敏在截断前完成。列表和详情包含 capabilities/granted_capabilities/recent_logs，始终不返回 endpoint_token。

SDK 使用说明见 [sdk/external/README.md](../sdk/external/README.md)。HTTP Handler可用http.StripPrefix挂载路径前缀。pull执行结果先原子持久化再回报，未确认回执会重试；副作用与本地写文件之间的崩溃窗口需业务幂等键配合。profile-actions服务端已于迁移38实现。

## 8. 第一期逐文件交付清单

- `migrations/00036_plugin_v21_life_feed.sql`：增加管理员实授能力、心跳日志、见闻表及单行配置，并提供完整 Down。
- `migrations/embed.go`：将显式迁移版本提高到 36。
- `internal/store/plugin_platform.go`：持久化实授能力和可选日志，记录授权审计并支持幂等回执重报。
- `internal/store/external_plugins.go`：列表输出声明、实授和最近日志，继续隐藏 endpoint_token。
- `internal/store/life_feed.go`：实现见闻幂等入库、租约领取、配额、重试、记忆晋升和保留期清理。
- `internal/store/library.go`：复用 Markdown 切片管道手动晋升，并将入库与完成标记原子提交。
- `internal/store/admin_console.go`：管理员编辑 bot_self 时保留原记忆主体。
- `internal/store/external_plugins_integration_test.go`：验证 v35 存量授权回填以及迁移 Up/Down 与现有插件生命周期。
- `internal/pluginhost/plugin_schema.go`：增加 text 和全部字段路径错误，并保留首错误兼容接口及显式 null。
- `internal/pluginhost/plugin_platform.go`：同步授权快照、清理日志及配置密钥，校验管理员授权集合。
- `internal/pluginhost/life_feed.go`：校验并清理公开素材，复用图片校验与事务外托管。
- `internal/pluginhost/plugin_schema_test.go`：覆盖嵌套错误、显式 null、日志裁剪脱敏及 UTF-8 文本清理。
- `internal/model/life_feed.go`：结合激活人设调用可选 vision 与 summary，复用已有合法模型用途。
- `internal/model/life_feed_test.go`：验证视觉输入与画面描述进入总结。
- `internal/scheduler/life_feed.go`：每30秒执行单并发总结，复用 jsonobject 并有界组织素材。
- `internal/qqruntime/runtime.go`：将见闻协程纳入现有启动、取消与等待退出生命周期。
- `internal/qqruntime/zzzzzzzzzzzzzzzzzzzzzz_life_feed_integration_test.go`：验证授权防自提权、幂等、记忆私聊/群聊召回门槛、压缩撤销及配额重试。
- `internal/transport/plugin_platform.go`：增加授权与详情接口、结构化配置错误和 scoped 能力检查。
- `internal/transport/life_feed.go`：增加异步见闻入口及管理员配置、重试、丢弃和晋升接口。
- `internal/transport/external_plugins.go`：注册新控制面并映射可读的停用冲突响应。
- `internal/transport/plugin_platform_test.go`：扩展原插件协议回归以覆盖字段错误和隐藏 Token 的详情响应。
- `internal/transport/plugin_v21_test.go`：验证能力 403 与共享协议 fixture。
- `internal/trace/trace.go`：提供统一凭据与 Bearer 脱敏入口。
- `sdk/external/go.mod`：定义 Go 1.26 独立嵌套模块，零 require。
- `sdk/external/manifest.go`：定义协议类型、四能力常量及 Schema Builder。
- `sdk/external/client.go`：实现带超时、APIError 与实授能力缓存的强类型客户端。
- `sdk/external/runner_pull.go`：实现注册心跳、配置回调、串行命令、回执重试与抖动退避。
- `sdk/external/runner_http.go`：实现带可选 Bearer 鉴权和路径前缀支持的 HTTP Handler。
- `sdk/external/ringlog.go`：实现并发安全、短值保护与下游同步脱敏的15行 slog 环形日志。
- `sdk/external/state.go`：原子持久化执行结果和回执状态以支持重启去重。
- `sdk/external/sdk_test.go`：用 httptest 覆盖客户端、双模式、重启、退避、日志和协议对拍。
- `sdk/external/examples/pullbasic/main.go`：以25行示例完成注册、热配置和 refresh 原始素材上报。
- `sdk/external/README.md`：说明模块引入、运行方式、持久化边界与后续预留能力。
- `sdk/external/testdata/protocol/manifest.json`：提供服务端和 SDK 共用的 Manifest/Schema 示例。
- `sdk/external/testdata/protocol/sync.json`：提供实授能力和配置同步快照示例。
- `sdk/external/testdata/protocol/heartbeat.json`：提供可选最近日志请求示例。
- `sdk/external/testdata/protocol/life-feed.json`：提供原始素材请求示例。
- `sdk/external/testdata/protocol/feed-result.json`：提供202受理结果示例。
- `web/admin/src/components/SchemaForm.vue`：增加稳定排序、折叠分组、多行文本和递归错误红框。
- `web/admin/src/components/pluginSchema.ts`：提取排序与数字编辑/提交转换，空串保存为 null。
- `web/admin/src/views/PluginsView.vue`：增加接入授权、详情授权编辑、日志和字段级保存错误。
- `web/admin/src/views/LifeFeedView.vue`：提供见闻配置、列表详情、重试丢弃和手动知识库晋升。
- `web/admin/src/views/MemoriesView.vue`：按主体区分管理员 Bot 设定与星奈见闻。
- `web/admin/src/api.ts`：将结构化 field_errors 传递给调用方。
- `web/admin/src/router.ts`：注册第15页星奈见闻。
- `web/admin/src/App.vue`：同步菜单图标顺序。
- `web/admin/src/pluginSchema.test.ts`：验证排序、空值提交及报错项展开。
- `web/admin/src/plugins.test.ts`：将菜单回归更新为15页。
- `docs/plugin-protocol.md`：保留原文档改动并将 v2.1 已实现部分转为正式契约。
- `docs/architecture.md`：更新迁移36基线及异步见闻、记忆和权限边界。
- `docs/implementation-plan.md`：将第一期标记完成并保留后续期次边界。
- `docs/admin-console.md`：记录第15页、字段错误、授权和见闻操作。
- `AGENTS.md`：更新迁移版本为36。
- `CHANGELOG.md`：记录本期功能与无新增环境变量。

管理台构建已同步生成 `web/dist/app.html` 与 `web/dist/assets/`，沿用现有忽略规则。架构、实施计划、后台文档、AGENTS 和 CHANGELOG 原本被仓库 .gitignore 排除，本期已在本地更新，未改变忽略规则。没有新增环境变量，因此 .env.example 无需新增项。

### 8.1 本期验证结果

在 Linux Go 1.26.10 与独立 PostgreSQL 17 测试容器中完成（仓库只读挂载），临时容器已清理：

| 命令 | 结果 |
| --- | --- |
| `go test -mod=vendor -race -count=1 ./...` | 通过 |
| `go vet -mod=vendor -tags=integration ./...` | 通过 |
| `go test -mod=vendor -race -tags=integration -count=1 ./internal/qqruntime` | 通过，约53秒，含四条原有核心红线及本期见闻测试 |
| `go test -mod=vendor -race -tags=integration -count=1 ./internal/store` | 通过，含迁移36的 Up/Down 与存量授权回填 |
| `(cd sdk/external && go test -race -count=1 ./... && go vet ./...)` | 通过 |
| `(cd web/admin && npm test && npm run build)` | 21项测试通过，生产构建通过 |
| `git diff --check` | 通过 |

本期没有部署到现有运行服务或应用迁移到现有数据库。后续保留：trigger_event 的主动唤醒、云端自主上网、NapCat 形象/空间、profile-actions 服务端、chat_tool 实现及独立 bili-watcher。真实插件、SeaweedFS 和远程模型的上线联调仍需在部署后进行；本期通过已有图片托管实现及 fake model/httptest 验证契约和事务边界。

## 9. 迁移38：profile_write原生形象请求队列

POST /api/plugins/v1/profile-actions要求Scoped Token且管理员实授profile_write，不接受Manifest自提权。请求只包含action、params与可选dedup_key，返回202 {"action_id":123}；同source/插件/非空键幂等。示例：

```json
{"action":"set_self_longnick","params":{"longNick":"今天听点爵士"},"dedup_key":"signature-20261206"}
```

支持全部9项NapCat原生Action，规范见[napcat-actions.md](napcat-actions.md)。16 MiB请求、最多6图、base64每图2 MiB，图片体单独存素材。插件不拥有开关、模块、状态、频率或熔断控制权；执行前重新检查插件启用和授权，撤权使未执行计划skipped。赞评也延迟5–40分钟，只能作用于≥60分QQ好友。无授权403、停用409，HTTP不等待模型或NapCat。

默认关闭的profile_config各子功能只需面板开启；后台分资料/空间两条协程按热配限频，风险即时独立熔断并通知管理员。头像vision审美≥7；公开灵感SQL排除private_only，成功头像/个签/说说写bot_self记忆。SDK ProfileAction新增可选DedupKey，RequestProfileAction无需额外模型Key。第8节验证结果仅指第一期历史记录；第三期数据库回归因本机无测试库而跳过，未做真实QQ写操作。
