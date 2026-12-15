# 外部插件协议 v2.4 与纯 Go SDK 规范

外部插件部署在独立仓库与独立进程/容器中。云端主程序仅提供注册、热配置、动作队列、目标策略、图文合并转发、无状态模型解析、见闻大脑总结、形象请求队列与回执查询，不执行外部插件代码或宿主机命令。内置编译期插件继续使用 [sdk/plugin.go](../sdk/plugin.go)。

---

## 1. 接入模式与认证

管理员在「插件管理 → 接入新插件」选择接入方式：

- **`pull` 模式**：适用于本地电脑/家庭 NAT 环境（**无需部署 FRP 内网穿透**）。面板创建槽位后签发一次性 `plugin_token`；插件启动注册并每 ≤30 秒心跳拉取最新配置与待执行命令。
- **`http` 模式**：填写插件服务根地址与可选出站服务 Bearer Token，云端请求 `{endpoint_url}/manifest` 完成发现，配置更新与动作由云端直接 HTTP 推送（支持 Docker 内网 HTTP、路径前缀与 Query 参数）。

插件接口 `/api/plugins/v1/*` 仅接受 `Authorization: Bearer <plugin_token>`（SHA-256 存库，单插件作用域，不可访问管理员接口或其他插件，支持面板随时轮换）；HTTP 插件的可选出站服务 Token 独立存库且绝不在接口或日志中回显。

推荐环境变量（均为示例占位）：

```text
LUNARVOW_BASE_URL=https://bot.example.com
LUNARVOW_PLUGIN_ID=daily-report
LUNARVOW_PLUGIN_TOKEN=<面板生成的一次性 Token>
```

---

## 2. Manifest 与动态配置 Schema

```json
{
  "plugin_id": "daily-report",
  "name": "每日资讯",
  "version": "2.2.0",
  "description": "在独立容器收集和整理公开资讯",
  "repo_url": "https://example.com/plugins/daily-report",
  "capabilities": ["push_forward"],
  "fulfills": ["daily_report"],
  "config_schema": {
    "topics": {"type":"list", "item_type":"string", "title":"关注主题", "order":1, "group":"基础", "default":["科技","游戏"]},
    "push_times": {"type":"list", "item_type":"time", "title":"推送时间", "order":2, "group":"基础", "default":["08:00","20:00"]},
    "count": {"type":"int", "title":"条数", "min":1, "max":20, "default":8},
    "prompt_note": {"type":"text", "title":"补充说明", "default":""},
    "images": {"type":"bool", "title":"配图", "default":true},
    "format": {"type":"select", "options":["short","full"], "default":"short"},
    "model_provider": {"type":"string", "special":"select_provider", "default":""},
    "api_key": {"type":"secret", "title":"外部服务密钥", "default":""},
    "sources": {"type":"list", "item_type":"object", "title":"信源", "default":[], "items":{
      "name":{"type":"string", "default":""},
      "url":{"type":"string", "default":""},
      "enabled":{"type":"bool", "default":true}
    }}
  },
  "actions":[{"id":"refresh", "label":"立即抓取", "description":"执行一次采集与整理"}]
}
```

- 支持字段类型：`string`/`text`/`int`/`float`/`bool`/`time`/`select`/`secret`/`list`/`object`，支持 `title`/`hint`/`default`/`options`/`min`/`max`/`items`/`item_type`/`special`/`order`/`group`。
- `list` 声明非空 `options` 时展示多选勾选芯片组，支持标量及 `{value,label}`（也可用 `title`）选项、全选/清空，按选项顺序提交去重值数组；后端同时校验元素类型与选项值，并按 `field[idx]` 返回错误。未声明或为空的 `options` 保持原有动态增删列表行为。
- `order` 控制字段稳定排序，`group` 渲染分组折叠卡片，`list<object>` 按 `name`/`title` 折叠展开（新增项与报错项自动展开）。
- 数字清空在编辑态保留空串，提交时递归转为 `null`；配置校验失败返回 `400 {"error":"配置校验失败","field_errors":[{"path":"sources[0].url","message":"..."}]}`，前端精确标红对应字段。
- `special: select_provider` 仅向管理员展示已配置服务商名称，不向插件下发主程序服务商密钥。插件 ID 与已有外部或内置插件冲突时返回 `409`。

---

## 3. 插件接口 `/api/plugins/v1`

所有响应均为 JSON，请求携带 `Authorization: Bearer <plugin_token>`：

| 方法与路径 | 请求 | 响应 |
| --- | --- | --- |
| `POST /register` | Manifest JSON（可直接提交或置于 `manifest` 字段） | `plugin_id, enabled, config_version, config_values, granted_capabilities` |
| `POST /heartbeat` | 可选 `plugin_id, status, summary, recent_logs` | 上述配置快照及 `pending_commands` |
| `POST /commands/:cid/finish` | `state: completed\|failed, result` | `saved: true` |
| `POST /digest` | `system, user, max_tokens?, json_object?, operation?`（需 `llm_digest`） | `200 {"text":"..."}` |
| `POST /push` | 通用图文合并转发推送（需 `push_forward`） | `run_id, state, duplicate, delivery_report` |
| `GET /runs` | 可选与 Token 一致的 `plugin_id` 查询参数 | `runs`（最近 20 次记录） |
| `POST /life-feed` | 上报原始公开素材或外部事件（需 `life_feed`） | `202 {"feed_id":123,"duplicate":false}` |
| `POST /profile-actions` | 提交个人形象或 QQ 空间请求（需 `profile_write`） | `202 {"action_id":123}` |

- **心跳与日志**：插件收到 `enabled=false` 时跳过业务执行并保持轻量心跳；`pending_commands` 领取时原子转为 `running`。`recent_logs` 省略或为 `null` 时保留旧日志，传入 `[]` 清空，非空时经脱敏并裁剪为最多 15 行、每行 ≤ 300 字符供面板抽屉查看。

---

## 4. 细粒度权限授权（声明与实授分离）

数据库严格区分 Manifest 声明的 `capabilities`（仅展示）与管理员实授的 `granted_capabilities`（`/register` 永远不可覆盖，防止自提权）。未授权调用返回 `403`，停用插件或关闭对应收集配置返回 `409`。

| 能力标识 | 对应接口 | 职责与边界 |
| --- | --- | --- |
| `llm_digest` | `POST /api/plugins/v1/digest` | 复用面板 digest 模型处理插件自带提示词与公开素材，不加载聊天记忆/用户画像，插件无需模型 Key |
| `push_forward` | `POST /api/plugins/v1/push` | 所有运行时的通用图文合并转发卡片（不写聊天轨迹、好感度、记忆与 RSI） |
| `life_feed` | `POST /api/plugins/v1/life-feed` | 上报原始公开素材（视频/字幕/番剧/听歌/文章/高优事件），**插件免配模型 Key**，由云端大脑统一总结入 `bot_life_feeds`、按门槛沉淀至 `bot_self` 记忆，并在 `trigger_event=true` 且高分时触发私聊/群聊见闻分享 |
| `profile_write` | `POST /api/plugins/v1/profile-actions` | 提交 9 项 NapCat 原生形象/空间动作请求，统一收口到云端频控账本、隐私过滤与双独立熔断器 |
| `pull_read` | Bot → HTTP 插件 `POST /pull` | Bot 按自身调度读取公开素材；复用见闻入库与云端模型总结，插件无需模型 Key，也不获得 `/life-feed` 主动上报权限 |
| `chat_tool` | `POST {endpoint_url}/chat-tools/:triggerId` | HTTP 聊天指令，手动授权，≥60 好友及 Option B 群门槛，独立零模型队列 |

---

## 5. 通用图文推送（`push_forward`）

```json
{
  "idempotency_key": "daily-report:2026-12-06",
  "trigger_kind": "scheduled",
  "title": "今日公开资讯",
  "item_count": 1,
  "nodes": [{"name": "每日资讯", "text": "标题、摘要与来源链接", "images": ["http://media:8888/image.gif"]}],
  "fallback_text": "精简文本",
  "summary_json": {"title": "今日公开资讯", "items": [{"title": "新闻标题", "summary": "纯文本摘要"}]}
}
```

- 请求体上限 16 MiB，最多 15 张图，单张 base64 解码 ≤ 2 MiB；支持无内嵌凭据 HTTP(S) 或 `base64://`。启用 SeaweedFS 时在事务外托管至 `plugins/` 目录。
- 目标为必选管理员与该插件已启用的额外目标，仍遵守负分、禁用群与好友校验；非空 `idempotency_key` 保证幂等。合并转发按 3200 字符 / 9000 UTF-8 字节 / 14 节点 / 6 图自动分包，协议拒绝递归二分至单节点后才降级文本。

---

## 6. 见闻上报与管理（`life_feed`）

```json
{
  "idempotency_key": "video:123",
  "kind": "video",
  "title": "公开见闻",
  "url": "https://example.com/video",
  "text": "字幕与简介",
  "meta": {"duration": 321},
  "images": [],
  "trigger_event": false
}
```

- 请求体上限 4 MiB，`kind` 支持 `video`/`anime`/`music`/`article`/`event`/`other`；文本去除控制字符并按 UTF-8 边界截断至 16 KiB，最多 6 张图，非空幂等键 ≤ 128 字节。
- 提交后立即返回 `202` 并唤醒后台单并发总结协程（3 分钟租约、最多重试 3 次、受每小时总结上限控制）；事务外调用可选 `vision` 与 `summary`（`purpose=memory`）结合激活人设打分与总结。
- 低于 4 分丢弃；达晋升门槛且具长期价值时写入 `user_memories(subject='bot_self', visibility='BOT_PUBLIC', visibility_level='chat_shareable', thread_id=NULL, admin_curated=false)`；不自动写入管理员全局知识库。
- 若 `trigger_event=true` 且 `interest_score >= 8` 且含标签，本地 BM25 匹配 ≥ 60 分好友公开记忆（最多 3 人）与近 24 小时活跃高分群（最多 2 群）生成 `external_event` 分享日程，受 `external_event_daily_limit` 封顶。

---

## 7. 个人形象与空间队列（`profile_write`）

```json
{
  "action": "set_self_longnick",
  "params": {"longNick": "今天听点爵士"},
  "dedup_key": "signature-20261206"
}
```

- 请求体上限 16 MiB，最多 6 张图（单张 base64 解码 ≤ 2 MiB），仅接受 9 项 NapCat 原生 Action（参数规范见 [napcat-actions.md](napcat-actions.md)）。
- 异步返回 `202 {"action_id":123}`，同 source/插件/非空 `dedup_key` 幂等。插件不拥有开关、频率或熔断控制权，执行前再次校验启用状态与 `profile_write` 授权，撤权后未执行计划记为 `skipped`。

---

## 8. HTTP 插件服务契约

| 云端调用 | 插件行为 |
| --- | --- |
| `GET /manifest` | 返回 Manifest JSON |
| `PUT /config` | 接收 `enabled, config_version, config_values`，更新本地配置快照 |
| `POST /pull` | 可选 PullRequest，返回原始 PullResponse；Bot 调用上限 55 秒 / 1 MiB，需管理员实授 pull_read |
| `POST /actions/:actionId` | 接收 `command_id, payload`，返回 `{"state":"completed"\|"failed","result":"简要结果"}`（Bot 调用上限 55 秒） |

所有出站 HTTP 调用均在数据库事务外执行，普通控制面单次超时 20 秒，`POST /pull` 与 `POST /actions/:actionId` 上限 55 秒；非 2xx 响应支持提取脱敏后的 JSON（`error`/`message`/`result`）或非 HTML 纯文本诊断信息。

---

## 9. 管理员控制面接口

所有写操作遵循 Cookie/Basic Auth + `X-CSRF-Token`：

| 接口 | 用途 |
| --- | --- |
| `POST /api/admin/plugins` | 创建 `pull` 槽位或发现 `http` 插件，支持可选 `granted_capabilities`（默认 `["push_forward"]`），返回一次性 Token |
| `GET /api/admin/plugins/:id` | 返回配置、声明/实授能力与最近 15 行日志（隐藏 `endpoint_token`） |
| `PUT /api/admin/plugins/:id/capabilities` | 更新实授能力列表并写审计 |
| `POST /api/admin/plugins/:id/token` | 轮换插件 Token |
| `PUT /api/admin/plugins/:id/config` | 校验并保存动态配置，失败返回 `field_errors` |
| `PUT /api/admin/plugins/:id/schedule` | 保存所有插件的北京时间定时动作配置（`schedule_enabled`、`schedule_times` 最多 6 项、`schedule_options`），热生效 |
| `POST /api/admin/plugins/:id/actions/:actionId` | 下发动作并返回 `command_id`（管理请求上限 10 分钟，单次 HTTP 动作上限 5 分钟） |
| `GET /api/admin/plugins/:id/commands` | 查看最近命令与回执 |
| `GET /api/admin/life-feeds` | 返回见闻配置及最近 100 条见闻详情 |
| `PUT /api/admin/life-feeds/config` | 热调 `enabled`、`promote_threshold`、`hourly_summary_limit`、`raw_retention_days`、`chat_context_limit`、`profile_context_limit`、`external_event_daily_limit` |
| `POST /api/admin/life-feeds/summarize-now` | 立即唤醒一次见闻总结 |
| `POST /api/admin/life-feeds/:id/retry\|discard\|promote` | 重新总结、丢弃或手动精选至全局知识库 |

---

## 10. 纯标准库 Go 插件 SDK（`sdk/external`）

`github.com/Airiseina/LunarVow/sdk/external` 为独立嵌套 Go 模块，**零第三方依赖**，开箱提供：
- 强类型 Manifest / Schema Builder 与六项能力常量（`CapPushForward`、`CapLifeFeed`、`CapProfileWrite`、`CapChatTool`、`CapPullRead`、`CapLLMDigest`）；
- `pull` / `http` 双模 `Runner`（30 秒心跳、配置热回调、原子命令持久化防重、指数退避与优雅停机）；
- 对接 `log/slog` 的脱敏环形日志处理器 `RingLogHandler`（保留最近 15 行，自动脱敏 Token 与 secret 字段）；
- 强类型客户端（`Digest`、`Push`、`ReportLifeFeed`、`RequestProfileAction`、`HasCapability`）。

详细用法与示例见 [sdk/external/README.md](../sdk/external/README.md)。

## 11. Bot 主动拉取（v2.2）

同服务器 HTTP 插件默认是被动服务，不需要主动注册、心跳、本地定时或出站 Token。Bot 发现 Manifest 后同步 PUT /config；后续配置、启停仍由 Bot 下发。HTTP 拉取资格只取决于 mode=http、enabled=true、管理员已授 pull_read，不以 pull 心跳在线标记为门槛。默认实授仍为 push_forward，声明或更新 Manifest 永不自提权。

Bot 调用 POST /pull，请求字段均可选，{} 表示最新资讯：

```json
{"topic":"","keywords":["AI","开源"],"limit":8,"fetch_article":false}
```

`keywords` 省略或为 `null` 时保留插件已有的面板主题提示；显式 `keywords: []` 表示本次按综合热榜召回，不叠加面板主题。

响应示例：

```json
{"items":[{"idempotency_key":"hot-briefing:sha256","kind":"article","title":"标题","url":"https://example.com/news","source":"来源","section":"科技","text":"精简摘录","images":[],"published_at":"2026-12-07T08:00:00Z"}],"summary":"采集说明"}
```

单次响应≤1MiB，宿主 HTTP 拉取上限5分钟，自主上网使用自身更短预算。SDK沿用Bearer鉴权、4MiB请求上限，停用409，未实现回调404。HandlePull 在 Runner 锁外执行，回调自行获取业务配置快照。公开素材的采集策略完全由插件定义。

Bot 在已有自主上网窗口（含管理员“立即上网”）读取 SurfTags，先调用获授的 HTTP 插件，发现/拉取累计预算25秒，各插件独立限时并为后续插件保留份额；入库从外层上下文另取最多15秒，不消耗拉取预算；按现有本轮条数设置补足其他来源。HTTP请求均在数据库短状态读写完成之后发起。离线、超时、错误只记录安全码并降级。

原始条目复用 ReportLifeFeed 的验证、图片准备与 AddLifeFeed 的幂等写入，再唤醒 RunLifeFeed；元数据保存 source/section，设置 trigger_event=true，按既有高分分享规则处理。pull_read 不需要额外授予 life_feed，也不让插件调用该上报接口。

### v2.4 通用宿主模型解析与定时动作

`POST /api/plugins/v1/digest` 使用 Scoped Token 与管理员实授 `llm_digest`，请求体最多 256 KiB。`user` 必须非空且最多 128 KiB，`system` 最多 16 KiB；`max_tokens` 默认4096并钳位128–8192；`json_object=true` 要求响应包含合法JSON对象。返回 `200 {"text":"模型原文"}`，无授权403，格式/体积错误400，模型错误走既有脱敏错误响应。模型使用面板 `digest` 绑定（未配置则跟随 `summary`），账本角色 `digest`、purpose `plugin`，不读取个人聊天记忆或画像。单次生成180秒，API上下文185秒、响应期限190秒。`operation` 仅接收1–48字符 `[a-z0-9._-]` 标签，记为 `plugin.digest.<tag>`，非法标签忽略并使用 `plugin.digest`。

定时配置复用既有 `schedule_enabled`、`schedule_times` 和 `schedule_options` JSONB，零新增迁移：

```json
{"schedule_enabled":true,"schedule_times":["08:30","20:00"],"schedule_options":{"action_id":"run_now","payload":{"custom":"value"}}}
```

每日最多6个北京时间槽位，自动去重排序；空 `action_id` 默认 `run_now`，历史简报参数被忽略。启用时校验插件声明了该动作。后台每30秒用短事务原子占位后提交，在事务外调用通用 `PluginAction`。自定义 `payload` 必须是JSON对象，宿主覆盖注入 `trigger_kind=scheduled` 与 `slot=YYYY-MM-DD HH:MM`。HTTP 插件立即执行 `/actions/{action_id}`；pull 插件进入持久命令队列，由心跳领取。同分钟不重复领取，错误记录在动作历史。旧版简报专属手动拉取转发入口和条数/主题/去重表单已移除；内容选择、提示词、排版及业务去重由独立插件负责。

托管二进制安装/升级先提交插件Scoped Token的hash，再将同一明文Token与回连地址送给Runner，首次启动注入 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_ID`、`LUNARVOW_PLUGIN_TOKEN`。容器安装先创建槽位，再生成带三项回连环境变量的Compose片段，插件启动后注册Manifest。回连地址优先 配置 `plugin_callback_url` / `LUNARVOW_PLUGIN_CALLBACK_URL`（Compose默认 `http://bot:8080`），其次安装请求BotURL，最后 `http://127.0.0.1:<listenPort>`。首次安装失败保留可重试槽位；未通过Manifest校验的新进程会被清理。

管理员轮换Token后，通过Runner控制面 `POST /runner/v1/plugins/{id}/callback` 更新 `{bot_base_url,plugin_token}`，持久化并重启运行中的插件；已停止的插件保持停止。更新失败保留数据库中的新hash，API返回明确 `warning`；容器插件轮换后需更新容器环境变量。Runner状态文件权限0600，回连凭据加入宿主trace与Runner日志脱敏。所有Runner/HTTP/模型调用均在数据库事务外执行。

## 12. 插件商店与伴生 Runner

先执行 `bot migrate up` 应用显式迁移 `00002_plugin_store.sql`。默认源指向
`https://raw.githubusercontent.com/Airiseina/local-plugins/main/plugins.json`，兼容独立插件仓库 `local-plugins` 的 schema v1；源中 `artifacts: {}` 表示尚未发布可下载产物。

商店后端不会执行插件二进制。可选服务 `cmd/plugin-runner` 单独运行，纯标准库、静态编译；bot 的 scratch 镜像、只读文件系统和 `cap_drop: [ALL]` 保持不变。启用时在部署环境设置以下变量，再启动伴生服务并重建 bot：

```text
LUNARVOW_PLUGIN_RUNNER_URL=http://plugin-runner:8099
LUNARVOW_PLUGIN_RUNNER_TOKEN=<bot 和 Runner 共用的随机密钥>
```

```sh
docker compose up -d --build plugin-runner bot
```

Runner 仅加入 `lunarvow_qq` 网络，不暴露宿主机端口、不挂载 Docker socket、不读取 bot 的环境文件。插件与 Runner 使用独立的 256 MiB 容器资源配额，版本与数据持久化到 `plugin_runner_data` 卷。独立部署可设置 `LUNARVOW_RUNNER_LISTEN`（默认 `0.0.0.0:8099`）及 `LUNARVOW_RUNNER_DATA_DIR`（默认 `/data/plugins`）。未配置 Runner 时，目录同步、预览、local_pull 槽位和 Compose 生成仍然可用，托管安装返回明确的不可用状态。

`deployment/runner.Dockerfile` 使用 Go 1.26.10 静态构建，再装入 Alpine 3.23，包含 CA 证书和时区数据，以 `10001:10001` 运行。Compose 传入 `TZ=Asia/Shanghai`，bot 默认连接 `http://plugin-runner:8099` 并透传同一控制面 Token；Runner 离线不阻断主聊天或管理台浏览。bot 的 Dockerfile 仍以 scratch 为最终镜像，`read_only`、`cap_drop` 和 `no-new-privileges` 保持原值。

管理员接口均继承 Cookie/Basic + CSRF：

| 方法 / 路径（前缀 `/api/admin`） | 用途 / 超时 |
| --- | --- |
| `GET, POST /plugin-store/registries` | 列表、新增源；20 秒 |
| `PUT, DELETE /plugin-store/registries/:rid` | 修改、删除源；20 秒 |
| `POST /plugin-store/sync` | `{registry_id}`，省略/0 同步全部启用源；30 秒 |
| `GET /plugin-store/catalog` | 聚合缓存、安装/更新/来源冲突/平台兼容状态与 Runner 状态；20 秒 |
| `POST /plugin-store/prepare` | `{registry_id, plugin_id}` 或 `{repo_url, plugin_id?}`；30 秒 |
| `POST /plugin-store/confirm` | `{stage_token, granted_capabilities: [...]}`；90 秒 |
| `POST /plugins/:id/upgrade` | 同源最新版本，保留配置与仍被声明的旧授权；90 秒 |
| `GET /plugins/:id/runner-logs` | Runner 最近 100 行脱敏日志；20 秒 |
| `POST /plugins/:id` | `operation=enable/disable/delete`；删除可传 `purge_data=true` |

源写入字段为 `name, index_url, download_proxy, enabled`，允许内网 HTTP 与 Query 参数，拒绝内嵌凭据和非 HTTP 协议。每源请求最多 15 秒 / 2 MiB；同步失败保留上次成功缓存与错误说明。下载代理按前缀拼接原 URL；前缀不以 `/`、`?` 或 `=` 结尾时自动补 `/`，目录同步和产物下载使用相同规则。

预览返回条目、能力增减、现有授权、推荐授权及十分钟有效的一次性 `stage_token`（最多 16 条）。确认时只接受能力白名单及插件已声明的能力，新安装未勾选的权限不授予；升级/重装在同一次 confirm 内保存本次勾选的实授能力并审计操作者，再同步 HTTP 插件配置。一键升级仅保留新版本仍声明的旧能力，不按推荐列表自动增权。不能覆盖内置 ID、跨源覆盖或降级。GitHub 直装读取默认分支 `plugin.yaml` 与最新正式 Release 的 `<plugin_id>_<version>_<os>_<arch>.tar.gz`，将资产文件名的平台部分转换为 `os/arch`；SHA-256 来自资产 digest 或同名 `.sha256`。多插件仓库可发布 Release `plugins.json` 并指定 `plugin_id`，也可使用 `tree/<branch>/<subdir>` 地址。

- `managed_binary`：优先选择与 Runner `os/arch` 对应的产物，未命中时兼容旧自定义源的 `os_arch` 键。下载校验后的新包先保留在临时目录，停进程后再替换版本目录；同版本重装也会应用新包，启动失败时恢复旧包与旧进程，并清理失败版本目录。通过固定 `<runner_url>/p/<id>` 复用 v2.2 HTTP Manifest/Config。新装失败且没有有效数据库槽位时，使用独立五秒上下文清理 Runner 孤儿进程并保留业务数据。
- `local_pull`：创建槽位并返回一次性 Scoped Token、各平台下载链接和启动命令。命令中的 bot 地址取当前管理请求的源站；通过反向代理访问时核对地址即可。升级该槽位会轮换一次性 Token，配置保留，授权按本次 confirm 保存。
- `docker_compose`：条目需包含 `docker_image`；返回随机出站 Bearer、唯一服务名、`lunarvow_qq` 外部网络及 Compose override 片段。先创建插件槽位并将回连地址、插件ID和Scoped Token写入Compose环境变量，启动后由插件注册Manifest，无需重复手动接入。

Runner 的 `/runner/v1/health`、`/runner/v1/plugins/:id/install|start|stop|logs|callback` 和 `DELETE /runner/v1/plugins/:id?purge_data=false` 需要控制面 Bearer；`/p/:id/*` 透传插件自身的 Authorization，不复用控制面密钥。安装请求包含 `version, artifact_url, download_proxy, sha256, max_bytes, entrypoint, bot_base_url, plugin_token`，默认下载上限 64 MiB，拒绝路径穿越、链接和特殊文件。`entrypoint` 使用 `binary, args, env`，`{data_dir}` 展开为跨版本数据目录。Runner 强制覆盖 HTTP 模式、关闭插件自定时，并注入随机回环端口、独立 32 字节 hex Bearer 与宿主回连凭据（`LUNARVOW_BASE_URL` / `LUNARVOW_PLUGIN_ID` / `LUNARVOW_PLUGIN_TOKEN`）；不继承 bot 或 Runner 控制面密钥。

`state.json` 原子替换并记录期望启停状态；重启恢复运行，SIGTERM/SIGINT 给子进程十秒退出时间。异常退出指数退避，十分钟内五次崩溃停止重试并标记 `crashed`；管理员可重新启用。日志每行最多 512 字符，脱敏 Bearer 和 PRIVATE KEY 块。卸载默认保留业务数据，Runner 离线时允许清理数据库记录并返回残留清理提示。所有下载、Runner 请求、Manifest/Config 同步均在数据库事务之外。

### 商店索引格式

插件仓库用 `plugin.yaml` 声明条目，发布工具将条目和各平台 Release 资产汇总为 `plugins.json`。版本使用语义化版本，使用通用模型解析的插件最小协议写作 `2.4`；运行形态支持 `managed_binary`、`local_pull`、`docker_compose`，后者额外提供 `docker_image`。

```yaml
schema_version: 1
plugin_id: cloud-briefing
name: 云端公开简报
author: Airiseina
version: "2.2.0"
description: 采集公开 RSS 供 Bot 阅读
repo_url: https://github.com/Airiseina/local-plugins
min_protocol: "2.2"
runtime: managed_binary
default_mode: http
tags: [news, rss]
capabilities: [pull_read, push_forward]
recommended_grants: [pull_read]
resources:
  memory_mb: 64
  requires_external_services: []
entrypoint:
  binary: cloud-briefing
  args: ["--data-dir", "{data_dir}"]
  env:
    PLUGIN_MODE: http
    PLUGIN_AUTO_SCHEDULE: "false"
```

`plugins.json` 顶层为 `{"$meta":{"schema_version":1},"plugins":{...}}`，`plugins` 的键必须等于条目的 `plugin_id`。每个条目包含上述描述字段，额外增加 `artifacts` map，键为 `linux/amd64`、`linux/arm64` 等 `os/arch`，值为 `{ "url": "https://…/plugin.tar.gz", "sha256": "<产物真实 SHA-256 的 64 位十六进制值>", "size": 123456 }`。空 map 可展示条目，但当前平台缺少产物时不能执行托管安装。加速前缀仅改变下载路由，校验仍针对原始产物的 SHA-256。只读 Runner 额外挂载 32 MiB、权限 `1777` 的 `/tmp` tmpfs，供托管插件创建临时文件。

### Managed Binary 环境约定

| 变量 | Runner 提供的值 |
| --- | --- |
| `PLUGIN_MODE` | `http` |
| `PLUGIN_AUTO_SCHEDULE` | `false`，由 Bot 调度 |
| `PLUGIN_SERVER_HOST` / `HOST` | `127.0.0.1` |
| `PLUGIN_SERVER_PORT` / `PORT` | 本次分配的随机回环端口 |
| `PLUGIN_SERVER_BEARER_TOKEN` / `BEARER_TOKEN` | 插件独立的 32 字节随机 hex Token |
| `DATA_DIR` / `PLUGIN_DATA_DIR` | 插件跨版本持久化业务数据目录（`{data_dir}`） |
| `LUNARVOW_BASE_URL` | Bot 回连地址（`LUNARVOW_PLUGIN_CALLBACK_URL`，Compose 默认 `http://bot:8080`） |
| `LUNARVOW_PLUGIN_ID` | 当前插件 ID |
| `LUNARVOW_PLUGIN_TOKEN` | 当前插件的 Scoped Plugin Token（用于调 `/api/plugins/v1/digest`、`push` 等） |
| `TZ` | Compose 提供的 `Asia/Shanghai` |

`entrypoint.env` 可以配置其他业务变量，以上模式、监听地址、端口及 Bearer 由 Runner 强制覆盖。插件工作目录是当前版本目录；`args` 中 `{data_dir}` 展开为独立的持久业务目录。控制面密钥与 Scoped Plugin Token 是不同凭据，插件不需要配置任何云端模型 Key。

### 管理台安装与权限交互

「插件管理」保留「已安装插件」和「插件商店」两个 Tab。商店支持搜索、运行形态筛选、源 CRUD/单源同步和 GitHub 直装；卡片仅呈现文字与本地样式，不加载外链图片。未连接 Runner 时仍可浏览目录、创建本地槽位或生成 Compose。

安装先调用 prepare 展示来源、版本变更、声明能力、新增能力与外部依赖，再由管理员勾选实授能力并 confirm。新安装按 `recommended_grants` 预选，可自由取消；只提交勾选项，声明本身不产生授权。升级预览沿用已有授权，管理员在确认页明确更改勾选时，后端在同一次 confirm 中保存并审计实授能力，再向插件同步配置；已安装卡片的「一键升级」更换同源版本、保留配置与仍被声明的旧授权，并清理已移除能力。失败的 confirm 需要重新预览，避免重用已消耗的 stage_token。

托管安装完成后可直接打开 SchemaForm 配置；本地安装结果仅在当前弹窗展示一次性 Token、下载链接和可复制命令，不持久保存到浏览器；Compose 结果可复制带回连凭据的override片段，启动后刷新插件列表。托管插件抽屉按需读取 Runner 状态、重启次数和最近日志。卸载弹窗默认保留业务数据，仅勾选「同时清理插件业务数据目录」才传 `purge_data=true`。

## v2.3 聊天指令工具（Stage 1）

HTTP 插件声明 `capabilities: ["chat_tool"]` 与 `chat_triggers`，管理员必须手动实授 `chat_tool`；注册和声明不能自提权，默认授权不包含此项。pull 模式不执行聊天工具。

```json
{
  "chat_triggers": [{
    "id": "identify", "aliases": ["#这是什么鸡"], "require_image": true,
    "allow_dm": true, "allow_group": true, "description": "识别附带或引用的单张图片"
  }]
}
```

触发 ID 遵循插件 ID 规范且唯一，每个插件最多 32 个触发器，每项 1–16 个别名；别名为去除首尾空格的 1–80 字符文本，不含控制字符。别名完全相等或其后接空白字符时匹配，仅将后续去空白参数作为 `text`。插件按 `plugin_id` 升序、触发器及别名按声明顺序选择第一个匹配项。

仅好感度 ≥60 的 QQ 好友可触发，匿名、负分、非好友或不足 60 分均不会得到门槛提示，而是遵循原入站规则。群聊采用 Option B：静默群不触发；群分 <60 必须真实 @机器人；群分 ≥60 且未静默时有无 @均可。发送前再次检查发送策略、负分、红线与群静默。

云端调用 `POST {endpoint_url}/chat-tools/:triggerId`，复用出站 Bearer Token，请求示例：

```json
{"command_id":"123","trigger_id":"identify","scope":"group","user_key":"20001","text":"额外参数","image_base64":"...","image_mime":"image/jpeg","image_url":"https://gchat.qpic.cn/..."}
```

`command_id` 是独立任务 ID 字符串，`scope` 为 `dm` 或 `group`，`user_key` 为发起人的 QQ 号。图片先取本条消息，再取同会话引用缓存，再通过 NapCat `get_msg` 回退；仅使用已有 QQ 图片安全下载器，最大 5 MiB，不转码。`image_url` 仅在候选引用含官方 QQ CDN URL 时提供，且可能为临时签名链接。合并转发不能直接识图。

响应 `{"reply_text":"这是一只...","quote_origin":true}`；`quote_origin=true` 引用原指令，省略/false 发送普通文本，本地缺图等提示总是引用原指令。`error` 可描述失败，云端使用简短通用失败提示，不向聊天转发原始异常。回复裁剪至 1500 字符。SDK 请求最大 8 MiB，响应最大 1 MiB；未知触发器/无处理器返回 404，停用返回 409，处理失败或响应超限返回 502。处理器在锁外运行，180 秒调用超时，HTTP 写期限 190 秒；共享客户端的短默认超时不会缩短工具期限。

任务仅存 `plugin_chat_jobs`，以 `(source_id,dedup_key)` 幂等，两个后台执行单元独立于聊天模型运行，主程序零 LLM Token，不进入 events/qq_messages/turns/jobs/actions/outbox、好感度、记忆或 RSI。任务租约 210 秒，过期 running 标记失败且不自动重放，避免上游或发信结果不确定时重复执行。数据库事务仅负责短状态读写，下载、插件 HTTP 与 NapCat 发信均在事务外。

托管插件自动获得 `DATA_DIR` 与 `PLUGIN_DATA_DIR`，均为持久化 `{plugin_id}/data` 目录，原有 `{data_dir}` 参数替换保持可用。
