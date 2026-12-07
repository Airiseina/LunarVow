# 外部插件协议 v2.2 与纯 Go SDK 规范

外部插件部署在独立仓库与独立进程/容器中。云端主程序仅提供注册、热配置、动作队列、目标策略、图文合并转发、见闻大脑总结、形象请求队列与回执查询，不执行外部插件代码或宿主机命令。内置编译期插件继续使用 [sdk/plugin.go](../sdk/plugin.go)。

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
| `push_forward` | `POST /api/plugins/v1/push` | 简报类图文合并转发卡片（不写聊天轨迹、好感度、记忆与 RSI） |
| `life_feed` | `POST /api/plugins/v1/life-feed` | 上报原始公开素材（视频/字幕/番剧/听歌/文章/高优事件），**插件免配模型 Key**，由云端大脑统一总结入 `bot_life_feeds`、按门槛沉淀至 `bot_self` 记忆，并在 `trigger_event=true` 且高分时触发私聊/群聊见闻分享 |
| `profile_write` | `POST /api/plugins/v1/profile-actions` | 提交 9 项 NapCat 原生形象/空间动作请求，统一收口到云端频控账本、隐私过滤与双独立熔断器 |
| `pull_read` | Bot → HTTP 插件 `POST /pull` | Bot 按自身调度读取公开素材；复用见闻入库与云端模型总结，插件无需模型 Key，也不获得 `/life-feed` 主动上报权限 |
| `chat_tool` | *(预留常量)* | 远期预留只读聊天查询工具能力 |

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
| `POST /pull` | 可选 PullRequest，返回原始 PullResponse；限 15 秒 / 1 MiB，需管理员实授 pull_read |
| `POST /actions/:actionId` | 接收 `command_id, payload`，返回 `{"state":"completed"\|"failed","result":"简要结果"}` |

所有出站 HTTP 调用均在数据库事务外执行，单次超时 15 秒。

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
| `POST /api/admin/plugins/:id/actions/:actionId` | 下发动作并返回 `command_id` |
| `GET /api/admin/plugins/:id/commands` | 查看最近命令与回执 |
| `GET /api/admin/life-feeds` | 返回见闻配置及最近 100 条见闻详情 |
| `PUT /api/admin/life-feeds/config` | 热调 `enabled`、`promote_threshold`、`hourly_summary_limit`、`raw_retention_days`、`chat_context_limit`、`profile_context_limit`、`external_event_daily_limit` |
| `POST /api/admin/life-feeds/summarize-now` | 立即唤醒一次见闻总结 |
| `POST /api/admin/life-feeds/:id/retry\|discard\|promote` | 重新总结、丢弃或手动精选至全局知识库 |

---

## 10. 纯标准库 Go 插件 SDK（`sdk/external`）

`github.com/Airiseina/LunarVow/sdk/external` 为独立嵌套 Go 模块，**零第三方依赖**，开箱提供：
- 强类型 Manifest / Schema Builder 与五项能力常量（`CapPushForward`、`CapLifeFeed`、`CapProfileWrite`、`CapChatTool`、`CapPullRead`）；
- `pull` / `http` 双模 `Runner`（30 秒心跳、配置热回调、原子命令持久化防重、指数退避与优雅停机）；
- 对接 `log/slog` 的脱敏环形日志处理器 `RingLogHandler`（保留最近 15 行，自动脱敏 Token 与 secret 字段）；
- 强类型客户端（`Push`、`ReportLifeFeed`、`RequestProfileAction`、`HasCapability`）。

详细用法与示例见 [sdk/external/README.md](../sdk/external/README.md)。

## 11. Bot 主动拉取（v2.2）

同服务器 HTTP 插件默认是被动服务，不需要主动注册、心跳、本地定时或出站 Token。Bot 发现 Manifest 后同步 PUT /config；后续配置、启停仍由 Bot 下发。HTTP 拉取资格只取决于 mode=http、enabled=true、管理员已授 pull_read，不以 pull 心跳在线标记为门槛。默认实授仍为 push_forward，声明或更新 Manifest 永不自提权。

Bot 调用 POST /pull，请求字段均可选，{} 表示最新资讯：

```json
{"topic":"","keywords":["AI","开源"],"limit":8,"fetch_article":false}
```

响应示例：

```json
{"items":[{"idempotency_key":"hot-briefing:sha256","kind":"article","title":"标题","url":"https://example.com/news","source":"来源","section":"科技","text":"精简摘录","images":[],"published_at":"2026-12-07T08:00:00Z"}],"summary":"采集说明"}
```

单次响应≤1MiB，Bot超时15秒；简报插件内部采集预算12秒，默认8条、最多20条，text≤2000字符，最多6个有效HTTP(S)图片链接，不下载配图、不调用插件LLM。SDK使用现有Bearer鉴权、4MiB请求上限，停用409，未实现回调404。HandlePull 在 Runner 锁外执行，回调自行获取一份业务配置快照，不阻塞配置更新。

Bot 在已有自主上网窗口（含管理员“立即上网”）读取 SurfTags，先调用获授的 HTTP 插件，发现/拉取累计预算25秒，各插件独立限时并为后续插件保留份额；入库从外层上下文另取最多15秒，不消耗拉取预算；按现有本轮条数设置补足其他来源。HTTP请求均在数据库短状态读写完成之后发起。离线、超时、错误只记录安全码并降级。

原始条目复用 ReportLifeFeed 的验证、图片准备与 AddLifeFeed 的幂等写入，再唤醒 RunLifeFeed；元数据保存 source/section，设置 trigger_event=true，按既有高分分享规则处理。pull_read 不需要额外授予 life_feed，也不让插件调用该上报接口。没有新增总控 Router、数据库迁移或独立总开关。

需要完整简报卡片时，管理员仍可 PluginAction(run_now)，此时插件按需配置出站 Scoped Token与自己的模型，push_forward 独立授权。本地/NAT插件继续使用原 pull 模式注册、30秒心跳和自定时，不受 HTTP 被动服务调整影响。
