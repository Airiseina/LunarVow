# 多平台聚合网关（Multi-Platform Aggregation Gateway）架构与实施指南

> **当前实现（2026-12-31）** 主仓已接入网关、账号绑定、视频分享（含 SPI Cookie 真实视频封面、群定时卡片与跨渠道防重）和管理台。下文的迁移设计与开发步骤记录原始方案，独立客户端的能力以运行时握手和实授权限为准。
> QQ 好友私聊及已准入高分群的定时/主动开场 B 站视频经 NapCat 生成原生小程序卡片（带视频首页封面图），生成失败或明确拒收时改发链接。见[发送契约与排障](#bilibili)。

---

<a id="bilibili"></a>
## B 站原生视频分享

QQ 好友私聊、跨平台绑定转发、后台测试、含视频的定时私聊及已准入高分群的定时/主动开场见闻分享共用这一流程。入站卡片仅供提取视频信息，绝不复用用户提交的 Ark。普通聊天正文中的网址不自动转卡片。

1. 发送器先在事务外解析视频封面：优先沿用巡航/取证透传的 `pic_url`；缺失时通过匿名 `/x/frontend/finger/spi` 获取 `buvid3`/`buvid4`（6 小时并发合并缓存）并调用公开接口 `https://api.bilibili.com/x/web-interface/view`（共用 4 秒预算、singleflight 去重、30 分钟有界缓存、遇 412 自动刷新 Cookie 重试一次）读取 `data.pic` 并归一为 `https://`，失败时输出脱敏诊断日志并优雅回退 B 站小程序图标。
2. 发送器用 8 秒预算调用 [`get_mini_app_ark`](https://napcat.apifox.cn/227738594e0)，传入 `type=bili`、单行规整后的标题与情绪吐槽推荐语、封面 `picUrl`、小程序页面 `jumpUrl` 和网页 `webUrl`（`get_mini_app_ark` 不计入已发气泡次数）。
3. [NapCat 4.18.42](https://github.com/NapNeko/NapCatQQ/blob/v4.18.42/packages/napcat-onebot/action/extends/GetMiniAppArk.ts) 默认返回可发送的 Ark 对象，也兼容文档中的 `data.data.ark` 字符串。发送器使用中间回执（`action:<id>:part-1`）单发一个 `json` 段，不混入引用、文字或表情。
4. 无可用卡片时直接以主回执发送标题、推荐语与链接。平台明确拒绝卡片时，中间回执不会提前将动作结算为 `not_sent`，同一 action 随即以主回执再尝试一次链接。已提交但超时、异步响应或缺少有效回执时保留未知状态，避免收件人收到两份。已确认的卡片若在客户端显示异常，服务端无法感知。
5. 收到链接时，在日志按 `action_id` 查找「视频卡片发送失败，改发链接」，根据 `stage`（`build_ark` / `send_card`）、`retcode`、`code` 与 `duration_ms` 排查：前者先检查 NapCat 的 Packet 服务与该扩展 Action 是否可用，后者检查账号和平台发送状态。后台入队成功后仍须等待 QQ 回执。
6. 视频阅读、不可读媒体静默计数与跨渠道防重：单轮最多并发解析 3 条视频（含直接引用卡片），官方 AI 总结或字幕缺失时结合标题、简介、热评与弹幕保留已有事实，并同步精选热评供 RSI 学习吐槽表达；跨平台合并历史不再向对话文本拼接 `[B站]`/`[QQ]` 前缀，改通过独立 `channel_context` 块告知当前平台与来源上下文。图片或视频读取连续失败时，按会话（`source+thread`）计数：前 4 次静默忽略，第 5 次自然吐槽一次网络，恢复可读后仅顺带提一次“网好了”并清零。主动见闻分享与群开场经 `bot_feed_claims` 跨群/私聊/空间统一占位防重复发送。

### 巡航与熔断

先升级 LunarVow，再升级 Sera。旧网关的严格枚举无法识别新增的 `video.recommend` 和 `video.popular`。升级后原 `video.view` 保留已有保护状态，只管理详情。推荐与热门各用自己的桶，互不替代。HTTP 412 仍立即熔断对应桶，业务码 -404 只影响单个视频。冷却结束后等待下一次真实请求探测。成功的公开详情按账号、凭据版本、视频与分 P 缓存 5 分钟。

列表成功但详情或补充取证不完整时保留已有信息。即时结果为 `status=partial` 和 `reason`，最近巡航状态记录为 `partial:原因码`。Sera 的 video 日志提供固定端点名、HTTP 状态和错误分类，不记录请求参数。

## 1. 当前项目基线

B 站私信与 QQ 发送分开结算。前者使用 Sera 的视频能力，只有文本能力时可发分享链接。后者始终走原生 QQ outbox。

| 模块 / 仓库 | 当前状态 | 关键位置与事实 |
| :--- | :---: | :--- |
| **LunarVow 数据库基线** | `00017` | `00013` 引入网关，`00014` 增加绑定与队列，`00015` 保留见闻视频 BV/av 引用，`00016` 新增跨渠道防重占位与自身形象隔离，`00017` 新增情绪控制模式与 B 站评论 RSI 进度。 |
| **LLM 按角色 5 并发池** | ✅ 已完成 | [internal/model/gateway.go](../internal/model/gateway.go)：7 个 LLM 角色（`chat`/`router`/`summary`/`memory_extract`/`vision`/`critic`/`digest`）各自独立默认 **5 并发**（`LUNARVOW_MODEL_ROLE_CONCURRENCY` 1..32，0 默认 5），`profile`/`qzone`/`sticker` 保留独立单槽，`probe` 不占业务槽；`chatLoop` 同步扩容至 5 并发，PG 默认连接池调至 16 |
| **独立 `digest` 解析队列** | ✅ 已完成 | [internal/worker/digest/worker.go](../internal/worker/digest/worker.go)：默认 5 按需消费者 + 64 容量 FIFO 背压队列 + 优雅 `Shutdown`；每日简报（`SummarizePluginMaterials`）与见闻总结（`SummarizeLifeFeed` + `RunLifeFeedConcurrent` 5 并发 PG `SKIP LOCKED` 排空）均已迁至 `Gateway.SubmitDigest`；`digest` 未单配时自动平滑回退当前版本 `summary` 绑定 |
| **Sera / BiliCat** | 独立客户端 | Compose 服务使用 `sera_data` 持久化，通过 `/bilicat/v1/ws` 连接。 |
| **LunarVow 多平台聚合网关** | 主仓已实现 | `internal/gateway/` 双驱动、独立巡航、私信队列、绑定与管理台功能测试。 |

---

## 2. 核心设计原则与边界

### 2.1 QQ 保留原生底座，其余平台走聚合网关
* **QQ（`qq_onebot11`）不走聚合网关**：继续由 `internal/napcat/`、`internal/qq/`、`internal/qqruntime/` 原生承载（高分群双态队列、话题软分轨、戳一戳、表情包公共池、QQ 空间、好友缓存、RSI 风格学习），保证 QQ 主链路零回归风险。
* **B 站、抖音、百度贴吧等外部平台统一走聚合网关（`internal/gateway/`）**：所有外部无头客户端（均不含 LLM、不含长期记忆、不含回复决策）通过**反向 WebSocket** 穿透 NAT 主动连接云端 LunarVow（免 FRP），由聚合网关统一承接：
  1. **动态发现接入平台**与能力实授管理；
  2. **私信/消息统一入站** → 进入 LunarVow 内部 LLM（`chat` 5 并发）生成回复 → 按 `source_id` 确定性回发原平台；
  3. **跨平台内容取证**（例如 QQ 收到 B 站分享卡片 → 经聚合网关调 Sera `inspect_video` → 进 `digest` 队列摘要 → 回注原 QQ 回合）；
  4. **按平台独立配置“刷视频/刷帖子”频率与作息** → 后台纯 Go 调度器拉取公开素材 → 写入 `bot_life_feeds` → 走 `digest` 队列消化并晋升 `bot_self` 长期记忆（各平台见闻自然反哺 QQ 聊天）。

### 2.2 四条不可突破的架构红线
1. **绝不引入 LLM 总控路由**：平台区分、入站归一化、出站回发、后台定时刷内容全部由纯 Go 确定性代码与 PostgreSQL 状态机驱动（`AGENTS.md` §3.1）。
2. **声明与实授权限严格分离**：无头客户端握手时只能**声明**自己具备的能力（`advertised_capabilities`），实际生效的权限取决于管理员在后台实授的 `granted_capabilities` 交集，严禁客户端自提权。
3. **跨平台身份与隐私硬隔离**：
   - 每个接入平台账号在 `sources(kind, account_id)` 拥有独立 `source_id` UUID；
   - `ThreadKey` 与 `ActorID` 强制带平台命名空间（如 `bilibili_im:<mid>:dm:<peer>`、`douyin_im:<uid>:dm:<peer>`、`tieba_im:<uid>:dm:<peer>`），绝不与 QQ 号混同；
   - 聚合网关私信进 LLM 时**仅允许读取同源 L0 会话历史 + `bot_self` 公开见闻记忆**，严禁跨源泄露 QQ 好友的 `private_only` 隐私，严禁进入 QQ 群巡检、表情收集、QQ 空间或 `capture_rsi_delivery` 风格学习。
4. **事务外执行一切外部 IO**：PostgreSQL 事务仅做短状态读写与落账；WS 发送、HTTP RPC、LLM 调用全部在事务外并带明确超时 `context.Context`。

---

## 3. 总体分层架构：双层驱动（Drivers） + 统一聚合中枢（Hub）

```mermaid
flowchart LR
    subgraph Native["基础底座（原生不动）"]
        NapCat["NapCat (QQ)\nOneBot 11 WS"] <--> QQRT["internal/qqruntime"]
    end

    subgraph ExternalClients["外部无头客户端（反向 WS，可跑家宽或容器）"]
        Sera["Sera (B 站 · 已完成)\n协议: bilicat.v1"]
        DY["抖音无头客户端 (规划)\n协议: channel.v1"]
        TB["百度贴吧无头客户端 (规划)\n协议: channel.v1"]
    end

    subgraph GW["LunarVow 多平台聚合网关 (internal/gateway)"]
        D_Bili["Driver: bilicat.v1\n/bilicat/v1/ws (零改动接 Sera)"]
        D_Chan["Driver: channel.v1\n/gateway/v1/ws (通用动态发现)"]
        Hub["Aggregation Hub\n连接注册表 · 能力交集 · 归一化事件 · Action 路由"]
        Bridge["Gateway Runtime & Outbox Sender\n入站入账 · LLM 回合调度 · outbox→actions→sources 回发"]
        BrowseSched["纯 Go 平台巡航调度器\n(internal/scheduler/gateway_browse.go)"]
    end

    subgraph SharedCore["LunarVow 共享大脑"]
        ModelGW["model.Gateway\n每角色 5 并发 (chat / digest / ...)"]
        DigestW["internal/worker/digest\n64 容量 FIFO 防积压队列"]
        LifeFeed["bot_life_feeds → RunLifeFeedConcurrent\n→ bot_self 公开记忆"]
        PG[("PostgreSQL 17\nsources / events / turns / actions / outbox")]
    end

    Sera <--> D_Bili --> Hub
    DY <--> D_Chan --> Hub
    TB <--> D_Chan --> Hub
    Hub <--> Bridge
    Bridge <--> PG
    Bridge <--> ModelGW
    BrowseSched -->|"按各平台频率下发 browse_feed"| Hub
    BrowseSched -->|"公开素材入池"| LifeFeed --> DigestW --> ModelGW
    QQRT -.->|"QQ 遇视频链接: inspect_video (≤6s)"| Hub
    QQRT -.->|"SubmitDigest (≤4s)"| DigestW
    QQRT <--> ModelGW
    QQRT <--> PG
```

### 3.1 推荐主仓新增目录边界

| 路径 | 职责 |
| :--- | :--- |
| `internal/gateway/` | 聚合中枢 `Hub`、标准内部模型（`InboundMessage`、`OutboundAction`、`BrowseItem`、`InspectEvidence`、`PlatformDescriptor`）、连接注册表、能力交集计算、告警通知回调 |
| `internal/gateway/bilicat/` | `bilicat.v1` 反向 WS 服务端驱动（`/bilicat/v1/ws`），严格对齐 `Sera` 的 Wire DTO、四步恢复握手（含 `meta.restored_ack` 与第二次 `meta.ready(resume)`）、`dm.ack`/`dm.window_end` 校验与 11 个 Action 调用 |
| `internal/gateway/channel/` | 通用 `channel.v1` 反向 WS 服务端驱动（`/gateway/v1/ws`），供抖音、百度贴吧等后续无头客户端即插即用 |
| `internal/store/gateway.go` | 聚合网关 PostgreSQL 短事务仓储（接入实例、平台频率设置、窗口/收件/消息/写保护账本、`outbox → actions → sources` 领取与单调回执结算） |
| `internal/scheduler/gateway_browse.go` | 按各接入平台独立配置的频率/作息窗触发 `browse_feed` 的纯 Go 调度协程（离线/熔断自然跳过） |
| `internal/transport/gateway.go` | 注册 `/bilicat/v1/ws`、`/gateway/v1/ws` 以及管理台 `/api/admin/gateway/*` 接口 |
| `web/admin/src/views/GatewayView.vue` | 管理台「多平台聚合网关」页面（接入凭证签发、动态发现平台卡片、能力实授开关、每平台刷视频/刷帖子频率与作息表单、熔断桶状态与手动试刷按钮） |

---

## 4. 两套接入协议契约

### 4.1 驱动 A：`bilicat.v1`（直连已完成的 Sera，零改动兼容）

对照 `E:\Document\Github\‌Sera\internal\transport\ws.go` 与 `protocol/v1/` 的真实实现，LunarVow 服务端 `/bilicat/v1/ws` 必须严格遵守以下握手与协议语义：

1. **握手认证与子协议**：
   - 校验 HTTP Header：`Authorization: Bearer <token>`（常量时间比对 `gateway_platforms.token_hash`）、`X-Self-ID`、`X-Client-Role: Universal`、`X-Store-ID`、`X-Instance-ID`；
   - 协商子协议 **`bilicat.v1`**，显式读上限 `256 KiB`，拒绝非文本帧与重复 JSON 键；
   - 无效令牌 `401`、账号越界 `403`、主版本不兼容 `426`、异 `store_id` 活跃在线冲突 `409`。
2. **四步可重入恢复握手（关键！不要简化掉最后一步）**：
   - Step 1：网关发 `meta.welcome`（含 `session_id`、`heartbeat_ms`、`ack_timeout_ms`、`max_frame_bytes`、`max_unacked`、`max_actions`、`granted`）；
   - Step 2：Sera 发 `meta.lifecycle(phase="connected", store_id, checkpoint_revision, capabilities, health)`；
   - Step 3：网关比对 `store_id` 与 `checkpoint_revision`：
     - 正常续传：发 `meta.ready(mode="resume", enabled, checkpoint_revision)`；
     - 首次接入或丢库不可恢复：发 `meta.ready(mode="bootstrap"|"reset", enabled, restore_id, checkpoint_revision, baseline_at)`；
     - 丢库可恢复（单帧预算内）：发 `meta.ready(mode="restored", enabled, restore_id, checkpoint_revision, baseline_at, points[])` → 等待 Sera 落盘 SQLite 后回 `meta.restored_ack(restore_id, store_id, checkpoint_revision)` → **网关再发第二次 `meta.ready(mode="resume", checkpoint_revision)` 作为最终已生效确认**（Sera 收到此帧才打开持久门禁）。
3. **收件确认与单窗闭环**：
   - 对每条 `dm.message` / `dm.self_observed` / `dm.revoked`，在 PG 短事务按 `(source_id, wire_event_id)` 幂等落库并推进 `channel_windows.received_through`（核对窗内 `ordinal` 不跳号），提交后回精确 `dm.ack`；
   - 收到 `dm.window_end` 核对 `record_count` 后落库并回 ACK，**仅在窗口完整闭合后**对最新未回复有效入站触发聊天 Turn（防止重放期间逐条抢答）；
   - 写动作（`send_dm_text` / 未来 `send_dm_video`）严格携带 `action_id`（即 `actions.id`）、`idempotency_key`、`expires_at`；遇 `status="unconfirmed"` / `outcome="unknown"` 或断连，恢复时仅调 `get_delivery` 对账，绝不自动重 POST。

### 4.2 驱动 B：`channel.v1`（面向抖音、百度贴吧及未来平台的通用动态发现协议）

供后续所有新无头客户端统一实现，挂载于 `/gateway/v1/ws`（子协议 `lunarvow.channel.v1`，单帧上限 `256 KiB`）：

1. **握手与动态发现**：
   - 请求头：`Authorization: Bearer <token>`、`X-Platform: <douyin|tieba|...>`、`X-Account-ID: <id>`、`Sec-WebSocket-Protocol: lunarvow.channel.v1`；
   - 客户端在 `meta.hello` 中动态声明自身元数据（支持管理台自动渲染）：
     ```json
     {
       "v": "1.0",
       "type": "meta.hello",
       "session_id": "...",
       "at": "2026-12-16T06:00:00Z",
       "data": {
         "platform": "tieba",
         "account_id": "123456",
         "display_name": "星奈的贴吧号",
         "instance_id": "uuid",
         "store_id": "uuid",
         "version": "0.1.0",
         "capabilities": ["im.receive", "im.send_text", "content.browse", "content.inspect"],
         "browse_schema": [
           {"key": "forums", "label": "关注的贴吧", "type": "list", "default": ["动漫", "二次元"]},
           {"key": "sort", "label": "排序方式", "type": "select", "options": ["hot", "latest"], "default": "hot"}
         ],
         "health": {"state": "ready", "auth": "ok", "circuits": []}
       }
     }
     ```
   - 网关校验 Token 与绑定后返回 `meta.ready(granted_capabilities, heartbeat_ms, max_unacked)`，并自动在 `gateway_platforms` 更新 `display_name`、`advertised_capabilities`、`browse_schema` 与在线状态（绝不覆盖管理员已设置的 `granted_capabilities`）。
2. **统一事件（Client → Gateway）**：
   - `im.message`（收到私信/提及：`event_id`、`peer_id`、`peer_name`、`thread_kind("dm"|"comment_mention")`、`text`、`attachments[]`、`occurred_at`）→ 网关 PG 幂等落库后回 `im.ack(event_id, disposition)`；
   - `status.changed`（登录失效、风控熔断、恢复在线）→ 网关更新健康态并合并告警给 QQ 管理员；
   - `meta.heartbeat`（每 20s，60s 超时断连）。
3. **统一动作（Gateway → Client，通过 `echo` 关联）**：
   - `im.send`（发送私信/回复，带 `action_id`、`idempotency_key`、`expires_at`、`peer_id`、`reply_to_id`、`text`、`media_ref?`；返回 `confirmed` + `platform_msg_id` / `not_sent` / `unconfirmed`）；
   - `im.get_delivery`（对未决 `action_id` 只读查账）；
   - `content.browse`（**按网关频率调度刷视频/刷帖子**：入参 `{limit, options, cursor?}`，返回标准公开条目列表 `items: [{external_id, kind("video"|"post"|"article"), title, url, author, text, tags, published_at, metrics}]`，**不含防盗链图片直传 vision**）；
   - `content.inspect`（按需精读单条视频/帖子链接，入参 `{ref, timeout_ms}`，返回精简文本证据供 `digest` 摘要）；
   - `admin.reset_circuit`（管理员手动复位指定熔断桶）。

---

## 5. 数据库增量迁移设计（`migrations/00013_multi_platform_gateway.sql`）

以下记录 `00013` 的初始设计。现行表结构还包括 [00014 绑定与队列](../migrations/00014_gateway_bindings_and_queues.sql) 和 [00015 视频引用](../migrations/00015_video_feed_refs.sql)。

### 5.1 新增与调整的数据表

| 表 / 变更 | 核心列与约束 | 用途 |
| :--- | :--- | :--- |
| **`bot_life_feeds` 约束放宽** | `CHECK (origin IN ('plugin', 'surf', 'gateway'))` | 允许聚合网关巡航采集的公开视频/帖子以 `origin='gateway'` 直接入见闻池（不伪造插件 ID），同步适配前端 `LifeFeedView.vue` 标签显示 |
| **`gateway_platforms`** | `id uuid PK`, `source_id uuid UNIQUE REFERENCES sources(id)`, `platform text` (`bilibili`/`douyin`/`tieba`...), `protocol text` (`bilicat.v1`/`channel.v1`), `account_id text`, `display_name text`, `token_hash text UNIQUE`, `enabled bool DEFAULT true`, `advertised_capabilities text[]`, `granted_capabilities text[]`, `browse_schema jsonb`, `store_id uuid`, `checkpoint_revision bigint DEFAULT 0`, `baseline_at timestamptz`, `online bool DEFAULT false`, `last_seen_at timestamptz`, `health_json jsonb`, `created_at`, `updated_at` | 动态发现注册表、独立接入 Token 鉴权、声明/实授能力分离、恢复锚点与实时健康快照 |
| **`gateway_platform_settings`** | `source_id uuid PK REFERENCES sources(id)`, `dm_enabled bool DEFAULT false`, `dm_reply_max_chars int DEFAULT 500`, `browse_enabled bool DEFAULT false`, `browse_runs_per_day int DEFAULT 3 CHECK (1..24)`, `browse_interval_minutes int DEFAULT 0 CHECK (0..1440)`, `browse_items_per_run int DEFAULT 2 CHECK (1..10)`, `window_start_hour int DEFAULT 9 CHECK (0..23)`, `window_end_hour int DEFAULT 23 CHECK (0..24)`, `browse_options jsonb DEFAULT '{}'`, `next_browse_at timestamptz`, `last_browse_at timestamptz`, `last_browse_status text`, `updated_at` | **每平台独立控制**：私信回复开关、刷视频/刷帖子频率（支持按日次数或固定分钟间隔）、单次条数、作息窗（支持 `0..24` 与跨零点）、平台个性化筛选参数 |
| **`channel_windows`** | `PRIMARY KEY (source_id, window_id)`, `peer_id text`, `old_anchor text`, `top_seq text`, `covered_to text`, `received_through bigint DEFAULT 0`, `expected_count bigint`, `coverage text` (`open`/`complete`/`partial`), `gap_reason text`, `baseline_at timestamptz`, `updated_at` | 支撑 `bilicat.v1` 单窗冻结 `ordinal` 校验、翻页补洞、缺口留痕与丢库 `ResumePoint` 恢复 |
| **`channel_inbox`** | `PRIMARY KEY (source_id, wire_event_id)`, `window_id uuid`, `peer_id text`, `seq text`, `kind text`, `disposition text` (`stored`/`duplicate`/`filtered`), `event_id uuid REFERENCES events(id)`, `created_at` | 幂等收件去重与 `dm.ack`/`im.ack` 凭证（完成投影后不长期冗余存原文） |
| **`channel_messages`** | `event_id uuid PK REFERENCES events(id)`, `source_id uuid NOT NULL`, `platform_message_id text`, `seq text`, `peer_id text`, `sender_name text`, `msg_type text`, `text_body text`, `attachments jsonb DEFAULT '[]'`, `platform_at timestamptz`, `time_trust text`, `revoked bool DEFAULT false`, `created_at` | 聚合网关各平台消息正文存储（与 `qq_messages` 物理分离，不污染 QQ 表结构） |
| **`channel_send_state`** | `PRIMARY KEY (source_id, peer_id)`, `last_in_seq text`, `last_consumed_seq text`, `last_block_seq text`, `privacy_denied bool DEFAULT false`, `unresolved_action_id uuid`, `not_before timestamptz`, `updated_at` | 云端持久化各平台单 peer 写保护（如 B 站 `21047`/未互关锁），客户端重建空库也绝不释放写保护 |

### 5.2 主仓现有 SQL / 代码的 5 处必须适配点（防踩坑清单）

1. **出站路由必须走 `outbox → actions → sources`**（`outbox` 和 `threads` 本身没有 `source_id`）：
   ```sql
   SELECT o.action_id, a.source_id, s.kind, s.account_id, a.destination,
          a.operation, a.idempotency_key, o.payload, o.fence, o.expires_at
   FROM outbox o
   JOIN actions a ON a.id = o.action_id
   JOIN sources s ON s.id = a.source_id
   JOIN threads t ON t.id = a.thread_id
   WHERE s.enabled AND a.source_id = $1 AND s.kind <> 'qq_onebot11'
     AND o.status = 'pending' AND a.status = 'authorized'
     AND o.next_attempt_at <= now() AND o.expires_at > now()
   ORDER BY o.next_attempt_at, o.action_id
   LIMIT 1 FOR UPDATE OF o SKIP LOCKED
   ```
   - 结算严格按 `(action_id, source_id, fence)` 条件更新：`confirmed` 写 `platform_message_id`/`platform_receipt`；`REPLIED`/`SUPERSEDED` 置 `outbox='cancelled'` + `actions='not_sent'`；`unconfirmed` 双方置 `unknown` 走 `get_delivery` 定期对账（绝不直接套用 QQ 的快速 `needs_attention` 逻辑）。
2. **L0 历史读取分离**：现有 `conversation_messages` 视图硬连 `qq_messages` 与 OneBot 数组；聚合网关聊天 Turn 直接读取 `channel_messages` + `actions`/`outbox`（同 `source_id` + `thread_id`）的专属 L0 查询，**不动现有 QQ 视图与冷归档**。
3. **RSI 触发器隔离**：核查 `migrations/00001_init.sql` 中的 `capture_rsi_delivery`，在 `00013` 中确保其仅针对 `sources.kind = 'qq_onebot11'` 生效，防止 B 站/抖音/贴吧私信污染 QQ 风格学习。
4. **QQ 分享卡片解析补齐**：在 `internal/qq/message.go` 的 `ParseSegments` 放行 OneBot `json` 段并做有界解包，提取脱敏后的规范视频引用（`BV`/`av`/`p`）与短标题（不把第三方标题混入红线检测 `m.Text`），供 QQ 聊天回合触发聚合网关的 `inspect_video`。
5. **与 `digest` 队列联动预算**：
   - **QQ / B 站实时看懂视频**：在 `internal/model` 新增 `SummarizeVideo(ctx, evidence)` 走 `Gateway.SubmitDigest`（`role="digest"`、`DigestTarget`、`purpose="memory"`）；全链总预算 **10 秒**（`inspect_video` ≤ 6 秒 + `SubmitDigest` 子 `ctx` 含排队 ≤ 4 秒，服从更早 Turn 截止），超时使用已有元数据/官方摘要平滑降级，**绝不迟到补发第二条**；
   - **后台平台刷视频/刷帖子**：`internal/scheduler/gateway_browse.go` 拉回公开文本与真实 `occurred_at`（**不传防盗链封面图进 `images`**），写 `bot_life_feeds(origin='gateway', kind='video'|'article'|'other')` 并触发 `Signals.WakeLifeFeed`，复用已落地的 5 并发 `RunLifeFeedConcurrent` 消化晋升 `bot_self`。

---

## 6. 管理后台与可观测性设计

Vue 3 管理后台提供独立导航页 **「多平台网关」（`GatewayView.vue`）**，后端挂载于 `/api/admin/gateway/*`（沿用 Cookie/Basic + CSRF 鉴权）：

| 接口 | 方法 | 用途 |
| :--- | :---: | :--- |
| `/api/admin/gateway/platforms` | `GET` | 列出所有已注册/动态发现的平台、在线状态、协议类型、声明与实授能力、健康/熔断桶、频率设置与最近巡航结果 |
| `/api/admin/gateway/platforms` | `POST` | 创建新平台接入位（指定 `platform`、`protocol`、`account_id`、名称），签发一次明文接入 Bearer Token（库内仅存 SHA-256） |
| `/api/admin/gateway/platforms/:id/token` | `POST` | 轮换接入 Token（立刻踢掉旧连接） |
| `/api/admin/gateway/platforms/:id/grants` | `PUT` | 管理员实授 `granted_capabilities`（与客户端 `advertised_capabilities` 取交集生效）及总启停 `enabled` |
| `/api/admin/gateway/platforms/:id/settings` | `PUT` | 热更新该平台的私信开关、**刷视频/刷帖子频率、作息窗、单次条数与平台动态表单选项** |
| `/api/admin/gateway/platforms/:id/recent` | `GET` | 最近各 10 条入站私信和出站操作，可回填测试参数 |
| `/api/admin/gateway/platforms/:id/test/health` | `POST` | 实时查询客户端健康与自身信息，更新健康快照 |
| `/api/admin/gateway/platforms/:id/test/inspect-video` | `POST` | 按 BV 号、av 号或 URL 取证，可选生成摘要 |
| `/api/admin/gateway/platforms/:id/test/video-comments` | `POST` | 按 aid 与可选 cursor 读取热评 |
| `/api/admin/gateway/platforms/:id/test/video-danmaku` | `POST` | 按 aid、cid 读取弹幕 |
| `/api/admin/gateway/platforms/:id/test/relation` | `POST` | 按 peer_id 查询关注关系 |
| `/api/admin/gateway/platforms/:id/test/verify-dm` | `POST` | 按 peer_id、seq、msg_key 和可选 occurred_at 复核回复 |
| `/api/admin/gateway/platforms/:id/test/delivery` | `POST` | 按 action_id 和 idempotency_key 对账 |
| `/api/admin/gateway/platforms/:id/test/send-dm` | `POST` | 真实发送测试私信，Sera 须附 reply_to 的 msg_key、seq 和 RFC3339 时间 occurred_at。用返回的操作 ID 和幂等键对账，HTTP 200 时仍须检查 result.outcome |
| `/api/admin/gateway/platforms/:id/test/send-video` | `POST` | `channel=qq` 向已绑定好友投递小程序卡片，入队返回 `queued`。选 `client` 时使用 B 站私信，须提供有效回复锚点。 |
| `/api/admin/gateway/bindings` | `GET`、`POST` | 列出或直接创建身份绑定，审核与解绑见 [v2 计划](multi-platform-gateway-v2-plan.md)。 |
| `/api/admin/gateway/platforms/:id/browse-now` | `POST` | 手动触发一次该平台刷视频/刷帖子（经信号通道即时唤醒，同 `surf-now`） |
| `/api/admin/gateway/platforms/:id/circuit/reset` | `POST` | 通过聚合网关向客户端下发 `reset_circuit` 复位指定熔断桶 |
| `/api/admin/gateway/platforms/:id` | `DELETE` | 停用并解绑接入凭证（保留历史审计与只读轨迹） |

---

## 7. 原始分阶段实施与验收清单

以下为最初五个里程碑的验收依据。回归时保持 `go test -mod=vendor -race -count=1 ./...` 与 `go vet -mod=vendor -tags=integration ./...` 全绿：

| 阶段 | 目标与交付物 | 核心验收标准 |
| :--- | :--- | :--- |
| **Step 1：迁移与存储层** | `migrations/00013_multi_platform_gateway.sql`、`internal/store/gateway.go`、隔离 `capture_rsi_delivery`、放宽 `bot_life_feeds.origin` | 迁移正/逆向与 `embed_test` 通过；`outbox → actions → sources` 不领取 QQ 动作，QQ 既有单测/集成测试 100% 零回归 |
| **Step 2：聚合网关 Hub + `bilicat.v1` 驱动** | `internal/gateway/{hub,types,registry}.go`、`internal/gateway/bilicat/`、`/bilicat/v1/ws` 端点与 Token 鉴权 | 使用 `Sera` 的真实协议用例完成四步恢复握手、心跳、断线重连、`dm.message`/`dm.ack`/`dm.window_end` 校验与 `get_delivery` 对账单测 |
| **Step 3：Sera 私信入 LLM + QQ 看懂 B 站视频** | 聚合网关聊天循环（独立同源 L0 + `bot_self`）、`internal/model` 新增 `SummarizeVideo`（走 `SubmitDigest` ≤4s）、`internal/qq/message.go` 有界解包 OneBot `json` 卡片 | ① B 站私信通过 Sera → 聚合网关 → `chat` 5 并发生成 → 回发原 B 站会话，零泄露 QQ `private_only` 记忆；② QQ 转发 B 站卡片触发 Sera `inspect_video`(≤6s) + `digest`(≤4s) 10 秒内自然接话，超时降级不迟发 |
| **Step 4：通用 `channel.v1` 驱动 + 平台独立巡航调度** | `internal/gateway/channel/`（`/gateway/v1/ws`）、`internal/scheduler/gateway_browse.go`（按平台频率/作息触发 `content.browse` → `bot_life_feeds`） | 模拟抖音/贴吧客户端连接即动态发现并上报 `browse_schema`；按平台独立频率巡航写入 `bot_life_feeds(origin='gateway')` 并由 `digest` 晋升 `bot_self`；离线/熔断跳过零积压 |
| **Step 5：管理后台与 Sera 增量补 `browse_feed`** | `/api/admin/gateway/*`、`GatewayView.vue`、`LifeFeedView.vue` 适配 `origin='gateway'` + 前端构建；按需在独立仓 `Sera` 补只读 `browse_feed` Action | 面板可视化动态发现平台、实授能力、热调每平台刷内容频率、手动试刷与一键复位熔断；全仓 `-race` / `vet` / 前端构建全绿 |
