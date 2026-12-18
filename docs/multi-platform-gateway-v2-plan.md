# 多平台聚合网关 v2 升级改造与双仓实施规范（Sera + LunarVow）

> **文档用途**：面向下一开发窗口与 Codex Worker 的**单一权威实施规格书**。新对话启动后请先完整通读本文件与 `AGENTS.md`，严格遵守其中的架构边界、硬约束与防混淆红线，**禁止擅自推翻或遗漏要点**。
> **制定时间**：2026-12-17

---

## 0. 开工前双仓事实基线（避免重复造轮子）

编码前务必确认两个仓库的当前真实状态：

| 仓库 | 本地绝对路径 | 当前基线 | 说明与注意事项 |
| :--- | :--- | :--- | :--- |
| **LunarVow**（主大脑） | `C:\Users\MECHREVO\orca\workspaces\LunarVow\feat-Multi-platform-expansion` | 分支 `feat-Multi-platform-expansion`，`HEAD = 215727c`；另有已 `git add` 暂存的 17 个手动测试功能文件（待 GPG 签名提交） | 已完成 `00013_multi_platform_gateway.sql`、`bilicat.v1` & `channel.v1` 驱动、管理台 `GatewayView.vue` / `GatewayTests.vue`、`model.Gateway` 7 角色 5 并发、`digest` 64 容量 FIFO 队列。**下一迁移版本号必须为 `00014`**。 |
| **Sera**（B 站无头客户端） | `E:\Document\Github\‌Sera` | `HEAD = 23fa644`；`docker-compose.yml` 已补充默认 `GOPROXY`（待提交） | **注意路径 `‌Sera` 前含零宽字符 `U+200C`，操作路径时务必精确复制，切勿手打导致找不到目录！** 已完成 M0–M3、WebUI、十桶熔断、WS 四步握手、`inspect_video`（含 B 站官方 AI 总结 `official` 与热评 `comments`）、`send_dm_text`。 |

> **未提交改动提醒**：开始新功能前，请先确认暂存区状态，切勿覆盖或回滚 LunarVow 已暂存的手动测试代码（`diagnostics.go` / `GatewayTests.vue` 等）以及 Sera 的 `docker-compose.yml`。

---

## 1. 绝对红线与防混淆清单（Next-Session Must-Read）

以下 7 条是用户明确拍板的核心设计决策，**任何 Worker 或后续对话均不得偏离**：

1. **【视频阅读铁律：AI 总结 + 必拉热评，严禁进视觉模型】**
   * 所有视频阅读场景（用户 QQ 转发、用户 B 站私信转发、后台定时刷视频、管理台手动测试）**一律禁止把视频封面/缩略图/截帧发送给 `vision` 视觉模型评判**。
   * 读取 B 站视频时，**必须同时拉取「B 站官方 AI 视频总结（`official`）」与「视频热评（`comments`）」**——**即使官方 AI 总结已经存在且完整，也必须拉取热评**，让机器人既懂视频内容又懂评论区风向/梗点。
   * 仅当官方 AI 总结缺失（`absent`）或生成中（`pending`）时，再自动回退补充拉取字幕（`subtitle`）/弹幕（`danmaku`），由轻量纯文本模型（`digest`）汇总为 ≤300 字纯文本摘要。
2. **【视频转发双向化：能读也能发，通道可选】**
   * 不只是 Bot 读取用户转发的视频，**Bot 也可以转发视频给用户**，并且支持选择转发通道：
     * **B 站客户端转发**（经 Sera `send_dm_video`，`msg_type=7` 视频卡片，风控/接口受限时可降级文本链接）；
     * **QQ 转发**（经 NapCat 发往 QQ 私聊，**严格限制仅限已审核绑定 QQ 且好感度 ≥ 60 的好友**）。
3. **【记忆分层铁律：未绑定严格仅 L0 瞬时，已绑定 ≥60 共享 L0–L3】**
   * **未绑定 QQ**（或待审核/已解绑/QQ 好感度 < 60）的 B 站/抖音/贴吧等外部平台账号：**只保留同源 L0 瞬时对话滑窗（供当前短对话连贯）+ 只读 `bot_self` 公开见闻，绝不触发 `a5_extract`，绝不进入 L1 / L2 / L3，绝不参与夜间记忆压缩**。
   * **已绑定 QQ（管理员面板审核通过）且 QQ 好感度 ≥ 60** 的外部账号：汇入该 QQ 好友统一身份域，**跨平台共享 L0–L3 完整上下文与长期记忆**（QQ + B 站 + 后续抖音/贴吧全共享）。
4. **【管理面板 L0 必须能看到所有网关消息】**
   * 修复管理后台「记忆管理 → L0」只查 QQ 的缺陷：无论外部账号是否绑定 QQ，其 L0 收发消息均须在管理面板 L0 可见（支持按来源平台筛选与绑定状态展示），同时**不动原有 `conversation_messages` SQL 视图**以免破坏 QQ 热/冷归档。
5. **【复用现有 `router`，禁止另建第二套 Router，并修好 `router` 模型独立配置】**
   * 直接复用 `internal/router/` 与现有 `router` 模型角色，**不要另造一套平行的 `GatewayRouter`**。
   * 严格遵守 `AGENTS.md` §3.1：普通闲聊走纯 Go 确定性分流（零多余 LLM 路由 Token），仅在需要语义判定（如联网查询、自然语言跨平台视频转发意图等）时调用 `router` 模型。
   * 修复管理台 `ModelsView.vue` 和 `internal/config/config.go`，让管理员能清晰、独立地为 `router` 角色配置专属模型与供应商（含环境变量默认值与可选“跟随摘要”）。
6. **【多级队列削峰，每 Worker 独立队列 + 每平台独立出站】**
   * 多网关平台先经过**统一接入缓冲队列**削峰（防消息瞬间涌入、WS 读协程零阻塞），经复用后的 `router` 自动分发到各 **Worker 专属有界队列**（`Chat` / `Video` / `MemoryExtract` / `Binding` / `Digest`），出站按「每在线平台 1 个独立 Sender 协程」隔离。
7. **【反过度防御与架构纪律】**
   * 动手前须遵守 `.agents/skills/anti-overdefense/SKILL.md` 与 `AGENTS.md`：除用户明确要求的「外部账号绑定 QQ 需管理员审核」外，禁止擅自新增额外审批门、二次开关或字面关键词黑名单；所有远程 HTTP/LLM/WS 调用严禁包在数据库事务内。

---

## 2. 详细改造方案（分仓库、分模块）

### 模块 A：Sera 仓库（`E:\Document\Github\‌Sera`）

#### A.1 用户自定义风控保护（热更新，无需重启）
* **现状根因**：
  * `internal/limits/limits.go` 与 `internal/delivery/dispatcher.go` 硬编码了全部阈值（每小时 20 条、账号冷却 10s、同会话冷却 20s、抖动 15%、连续失败 3 次熔断、默认退避 60s、`21046` 锁 24h、`25003/25005` 隐私拒收 `MaxInt64` 永久锁死）。
  * `internal/config/config.go` 未暴露上述字段，且轮询下限写死为 `active ≥ 20s / normal ≥ 60s / idle ≥ 120s`。
  * `limits.go`（L315-323）存在**错误连坐**：任意陌生人触发过 `21047` 或 `25003/25005`，就永久禁用全局 `dm.write` 桶的手动复位按钮。
  * `internal/webui/server.go`（L639）写死 `"limit": 20`。
* **具体改造**：
  1. **配置结构体（持久化到 `sera.json`，支持环境变量与 WebUI 热保存生效）**：
     ```json
     "risk_policy": {
       "dm_hourly_limit": 20,              // 范围 1..200，默认 20
       "dm_account_cooldown_ms": 10000,    // 范围 1000..300000，默认 10000
       "dm_peer_cooldown_ms": 20000,       // 范围 1000..600000，默认 20000
       "jitter_percent": 15,               // 范围 0..50，默认 15
       "circuit_failure_threshold": 3,     // 范围 1..20，默认 3
       "circuit_default_cooldown_ms": 60000, // 范围 5000..3600000，默认 60000
       "code_21046_lock_hours": 24,        // 范围 1..168，默认 24
       "privacy_deny_lock_hours": 24,      // 范围 0..720，默认 24（0 表示永久锁）
       "allow_video_text_fallback": true   // send_dm_video 卡片受限时是否允许文本链接降级
     }
     ```
     * 同时将 `poll_active_ms` 下限从 `20000` 放宽到 `5000`（默认值仍保持安全档 `20000 / 60000 / 120000`）。
  2. **`limits.Manager` 动态策略指针**：
     * 持有并发安全的 `Policy()` / `UpdatePolicy(RiskPolicy)`（`sync.RWMutex` 或 `atomic.Pointer`）；
     * `ApplyPositiveJitter`、`CheckWriteTx`、`ReserveWriteTx`、`Observe`、`TripTx` 与 `dispatcher` 全部读取当前策略值，彻底消除硬编码魔数；
     * `25003`/`25005` 隐私拒收按 `privacy_deny_lock_hours` 设置到期时间戳（仅当配置为 `0` 时写入 `MaxInt64`）。
  3. **解耦全局复位与单会话保护**：
     * `ResetCircuit("dm.write")` 仅在「存在未对账写动作（`writes.state IN ('sending','unconfirmed')` 或 `peer_limits.unresolved=1`）」或「未到期的账号级 `21046` 硬锁」时拒绝，**不再因单个 peer 的 `21047` / `25003` 连坐阻断全局 `dm.write` 复位**。
     * 新增接口 `POST /api/circuits/peers/:peer/clear`：允许用户单独清除指定 peer 的 `21047` 锁、隐私拒收锁或冷却（若 `unresolved=1` 仍拒绝，守住防重发底线）。
     * 新增配置读写接口 `GET /api/config/risk`、`PUT /api/config/risk`（保存写盘 + 立即热更新内存策略）；`/api/circuits` 返回真实的 `hourly.limit`（不再写死 20）。
  4. **Sera WebUI（`web/ui/src/views/CircuitsView.vue`）**：
     * 新增「风控保护策略」面板，提供 **保守 / 标准（默认）/ 宽松 / 自定义** 四档预设一键填充 + 全字段表单 + 即时保存生效；
     * 会话级保护表格每行增加 **「解除限制」** 按钮（`unresolved=1` 时置灰并提示原因）。

#### A.2 实现 `send_dm_video`（支持 Bot 通过 B 站客户端转发视频）
* **现状根因**：`protocol/v1/actions.go` 已有 `SendDMVideo` / `SendDMVideoParams{ReplyTo, Video: SendVideoRef{AID, BVID}}` / `Receipt{MsgType: 7, Format: "video_card"}`，但 `dispatcher.go` L206 直接返回 `ErrUnsupported`，`im/send.go` 仅有 `SendDMText`。
* **具体改造**：
  1. 在 `internal/platform/im/send.go` 实现 `SendDMVideo(ctx, snap, peer, install, videoCard)`：
     * 通过 `video.Client.View`（或缓存元数据）补全视频的 `aid`、`bvid`、`title`、`author`、`thumb`（**纯元数据填卡，不走任何视觉模型**）；
     * 按 B 站 IM 分享协议构造 `msg[msg_type]=7` 与 `msg[content]`（`{"source":5,"id":<aid>,"bvid":"BV...","title":"...","author":"...","thumb":"..."}`），走现有 `NewSingleShotClient` 单发 POST（绝不自动重试 POST），回执 `Receipt{MsgType: 7, Format: "video_card"}`；
     * 若 `video_card` 因 B 站上游返回不支持/参数风控且 `allow_video_text_fallback=true`（或调用方指定），清晰返回对应错误码供上层或按配置回退 `SendDMText`（带规范 `https://www.bilibili.com/video/BV...` 链接），绝不静默重复双发。
  2. 在 `internal/delivery/dispatcher.go` 放行 `v1.SendDMVideo`：
     * 复用与 `SendDMText` **完全一致的** `writes` 双键幂等账本、`dm.write` 限流/熔断、peer 冷却与 `get_delivery` 对账闭环；
     * 仅在 `ReplyTo` 校验与 B 站会话风控保护通过后执行写动作。
  3. 握手能力清单声明 `dm.video`（由 LunarVow 管理员在后台显式勾选实授后生效，遵守声明/实授分离红线）。
  4. 补充单元测试（`im/send_test.go`、`delivery/dispatcher_test.go`、`limits/limits_test.go`、`webui/webui_test.go`）并重编 Sera WebUI 静态资源。

---

### 模块 B：LunarVow 数据库增量迁移（`migrations/00014_gateway_bindings_and_queues.sql`）

> 严禁修改 `00001`～`00013` 历史迁移；同步更新 `migrations/embed.go` 及迁移测试。

1. **通用跨平台身份绑定表 `platform_identity_bindings`**（B 站、抖音、贴吧及后续平台全部共用）：
   ```sql
   CREATE TABLE platform_identity_bindings (
       id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
       gateway_source_id     uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
       platform              text NOT NULL,
       external_user_id      text NOT NULL,
       external_display_name text NOT NULL DEFAULT '',
       qq_source_id          uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
       qq_actor_id           text NOT NULL,
       status                text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'revoked')),
       requested_by          text NOT NULL CHECK (requested_by IN ('admin', 'external_dm', 'qq_dm')),
       request_note          text NOT NULL DEFAULT '',
       video_forward_target  text NOT NULL DEFAULT 'inherit' CHECK (video_forward_target IN ('inherit', 'auto', 'client', 'qq')),
       reviewed_by           text,
       reviewed_at           timestamptz,
       created_at            timestamptz NOT NULL DEFAULT now(),
       updated_at            timestamptz NOT NULL DEFAULT now()
   );
   -- 同一外部账号最多只有一条 pending/approved 记录
   CREATE UNIQUE INDEX idx_platform_bindings_ext_active
       ON platform_identity_bindings (gateway_source_id, external_user_id)
       WHERE status IN ('pending', 'approved');
   -- 同一个 QQ 好友在同一个外部平台实例下唯一绑定一个外部账号（但允许同时绑定 B 站 + 抖音 + 贴吧）
   CREATE UNIQUE INDEX idx_platform_bindings_qq_active
       ON platform_identity_bindings (gateway_source_id, qq_actor_id)
       WHERE status IN ('pending', 'approved');
   CREATE INDEX idx_platform_bindings_qq_lookup
       ON platform_identity_bindings (qq_source_id, qq_actor_id, status);
   ```

2. **网关持久化回合队列表 `gateway_turns`**（替代内存单 channel，解决重启丢单、同用户抢话与跨平台公平调度）：
   ```sql
   CREATE TABLE gateway_turns (
       id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
       source_id        uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
       thread_id        uuid NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
       event_id         uuid NOT NULL UNIQUE REFERENCES events(id) ON DELETE CASCADE,
       peer_id          text NOT NULL,
       status           text NOT NULL CHECK (status IN ('queued', 'routing', 'waiting_video', 'running', 'completed', 'cancelled', 'expired', 'failed')),
       route_kind       text NOT NULL DEFAULT 'chat', -- chat / lookup / video_forward / binding
       route_payload    jsonb NOT NULL DEFAULT '{}'::jsonb,
       video_context    text NOT NULL DEFAULT '',
       search_context   text NOT NULL DEFAULT '',
       lease_owner      text,
       lease_until      timestamptz,
       fence            bigint NOT NULL DEFAULT 0,
       attempt          int NOT NULL DEFAULT 0,
       max_attempts     int NOT NULL DEFAULT 2,
       error_code       text NOT NULL DEFAULT '',
       deadline_at      timestamptz NOT NULL,
       created_at       timestamptz NOT NULL DEFAULT now(),
       updated_at       timestamptz NOT NULL DEFAULT now()
   );
   CREATE INDEX idx_gateway_turns_claim
       ON gateway_turns (status, source_id, created_at)
       WHERE status IN ('queued', 'routing', 'waiting_video', 'running');
   CREATE INDEX idx_gateway_turns_thread_active
       ON gateway_turns (thread_id)
       WHERE status IN ('routing', 'waiting_video', 'running');
   ```

3. **`gateway_platform_settings` 扩展字段**：
   * 新增 `video_forward_target text NOT NULL DEFAULT 'auto' CHECK (video_forward_target IN ('auto', 'client', 'qq'))`（默认转发视频通道）；
   * 新增 `max_concurrent_turns int NOT NULL DEFAULT 2 CHECK (max_concurrent_turns BETWEEN 1 AND 8)`（单平台并发聊天上限，防单平台打爆整个池）。

---

### 模块 C：LunarVow 多级队列 + 复用现有 `internal/router` + `router` 模型独立配置

#### C.1 修复 `router` 模型的独立配置（管理台 + 环境变量）
* **现状问题**：`ModelsView.vue` 将 `router` 命名为「联网路由」且不可选跟随，且 `config.go` 与 `cmd/bot/main.go` 缺少独立环境变量导致默认 `Uniform` 绑死在主对话模型上。
* **改造**：
  1. `internal/config/config.go` 新增配置项与环境变量：
     * `model.router_provider`（`LUNARVOW_ROUTER_PROVIDER`）、`model.router_model`（`LUNARVOW_ROUTER_MODEL`），与现有 `QQ_VISION_*`、`RSI_CRITIC_*` 风格完全一致；
     * `cmd/bot/main.go` 的 `modelSettings` 优先绑定独立配置的 `router` 目标，未配时沿用默认。
  2. `internal/model/gateway.go`：`RouterTarget(bindings Bindings) Target` 支持当 `router` 绑定为 `disabled`/空时平滑跟随 `summary`（与 `DigestTarget` 对称），并同步更新 `ValidateContext` 允许 `router` 设独立 Provider+Model 或跟随 `summary`。
  3. `web/admin/src/views/ModelsView.vue`：
     * 角色标签从 `'联网路由'` 改为 **`'消息路由'`**（保留 `router` 英文 key 与简洁说明：负责联网判断及多源语义分流），下拉支持任意已配 Provider + 独立模型名，也可选择「跟随摘要」，支持单独「测试连接」。

#### C.2 三级队列 + 复用现有 `internal/router/` 架构
彻底重构 `internal/gateway/runtime.go` 中「内存单 `chan` + 全平台单协程出站」瓶颈，**复用 `internal/router/` 包**构建统一调度链路：

```text
[Sera / 抖音 / 贴吧 WS]
   │  (短事务写 channel_messages + gateway_turns(status='queued')，立刻回 ACK，零阻塞)
   ▼
[第一级：GatewayIngressQueue（多网关统一削峰队列）]
   │  • 内存有界缓冲（如 cap=128）+ PG 定时补扫（重启不丢单、队列满绝不阻塞 WS）
   │  • 按 source_id 轮询出队（公平调度，防止单平台刷屏饿死其他平台）
   ▼
[复用 internal/router（tRPC-Agent-Go StateGraph，不另建第二套 Router）]
   │  • QQ 分支：保持原有 NewIngress 不动，100% 零回归
   │  • 网关分支：
   │     Step 1（纯 Go，0 Token）：联查 platform_identity_bindings(approved) + qq_relations(score>=60)
   │     Step 2（纯 Go，0 Token）快速分类：
   │       - 绑定申请指令（如明确申请绑定 QQ） ──► 投递 BindingWorker 队列
   │       - 消息含 B 站视频卡片/链接 ───────────► 投递 VideoWorker 队列（取 AI 总结+热评后回注 ChatWorker）
   │       - 已绑定且 QQ>=60 好友消息 ───────────► 同步写入 a5_extract 投递 MemoryExtract 队列（未绑定不投递！）
   │       - 触发联网/跨平台转发等语义线索 ──────► 复用现有 router 模型（model.Gateway.Route 扩展），判定后分发对应 Worker
   │       - 普通私信闲聊 ──────────────────────► 直接投递 ChatWorker 队列（零额外 LLM 调用）
   ▼
[第二级：各 Worker 专属有界队列（故障隔离 + 独立背压）]
   ├─ ChatWorker 队列（PG gateway_turns 底座，N 并发）
   │    • FOR UPDATE SKIP LOCKED + NOT EXISTS(同 thread_id 正在 running) → 同用户绝不抢话
   │    • 单 source_id 运行中数量 < max_concurrent_turns → 跨平台公平
   │    • model.Gateway 新增 lane="gateway_dm" 有界槽（容量 max(2, roleConcurrency-2)）→ 永不饿死 QQ 主聊天
   ├─ VideoWorker 队列（有界 FIFO cap=32，2 并发）
   │    • 承接「用户转发视频阅读」「后台巡航视频取证」「Bot 转发视频给用户」
   │    • 内置 5 分钟同 BVID/AID 去重缓存（单飞/缓存护风控）
   ├─ MemoryExtract 队列（直接复用现有 PG jobs(kind='a5_extract') 3 并发池）
   ├─ BindingWorker 队列（轻量有界队列 cap=32，1 并发：落库 pending + 推送通知 QQ 管理员）
   └─ DigestWorker 队列（直接复用现有 internal/worker/digest 64 容量 FIFO）
   ▼
[第三级：每平台独立 Outbox Sender（1 在线 source_id = 1 独立协程）]
   ├─ Sender(bilibili)：会话上线按 sessionCtx 启动、离线自动退出；独立消费自己的 ClaimGatewayOutbox + get_delivery 对账（支持 send_dm_text & send_dm_video）
   ├─ Sender(douyin / tieba)：完全故障隔离，单平台抖动不影响其他平台
   └─ QQ 原生 Outbox：保持不变，新增接收跨平台视频转发投递（经绑定与 ≥60 双重校验）
```

---

### 模块 D：跨平台账号绑定 QQ（≥60 好友 + 管理员审核）与记忆分层（L0–L3）

#### D.1 绑定与审核闭环
1. **发起方式**：
   * **方式一（管理台直接绑定）**：在管理员后台「多平台网关 → 账号绑定」页（或好友详情中）直接选择：**外部平台 + 外部 UID（支持从最近入站私信下拉回填）+ ≥60 分 QQ 好友 + 默认视频转发渠道**，一键创建并生效（`status='approved'`）。
   * **方式二（好友私信申请 → 管理员审核）**：好友在外部平台私信发起绑定申请（例如明确给出要绑定的 QQ 号）→ `BindingWorker` 写入 `status='pending'` 并私聊推送提醒给 QQ 管理员 → 管理员在后台「待审核」列表中看到 **外部平台/UID/昵称 ↔ 目标 QQ 号/当前好感度**，点击 **「通过」** 或 **「驳回」**。
2. **后端强校验与动态生效**：
   * 管理员点「通过」或直接绑定时，后端必须在短事务内校验 `qq_relations(target_type='user', target_id=qq_actor_id).score >= 60`，不达标返回明确报错；
   * 每次外部私信进入记忆检索、记忆提炼或跨平台 QQ 转发时，**实时联查 `platform_identity_bindings(status='approved') JOIN qq_relations(score >= 60)`**——一旦管理员解绑或该好友好感度跌破 60，立刻自动退回「仅 L0 瞬时记忆」状态，零残留越权。
3. **管理台接口（挂载 `/api/admin/gateway/bindings*`）**：
   * `GET /api/admin/gateway/bindings`（支持按 `status` / `platform` / `qq_actor_id` 筛选，返回关联 QQ 好感度与昵称）
   * `POST /api/admin/gateway/bindings`（管理员直接创建生效绑定）
   * `POST /api/admin/gateway/bindings/:id/approve`（审核通过，强校验 ≥60）
   * `POST /api/admin/gateway/bindings/:id/reject`（驳回）
   * `POST /api/admin/gateway/bindings/:id/revoke`（解绑）
   * `PUT /api/admin/gateway/bindings/:id/settings`（热更新该绑定好友的 `video_forward_target`）

#### D.2 记忆分层规则与实现边界
| 外部账号状态 | 读取上下文 | 写入长期记忆（L1/L2/L3） |
| :--- | :--- | :--- |
| **未绑定 / 待审核 / 已解绑 / QQ 好感度 < 60** | 仅读**同源 L0 近期 12 条瞬时滑窗** + 只读 `bot_self` 公开见闻。**严禁接触任何 QQ 记忆**。 | **严格禁止**：不写 `a5_extract`，不写 L1/L2/L3，不进夜间压缩。 |
| **已审核绑定 且 QQ 好感度 ≥ 60** | 复用 QQ 好友完整记忆装配链路：**L3 画像/专属称呼** + **L1 `user_memories`**（含 `chat_shareable` 与私聊本人 `private_only`，绝不外泄给群聊）+ **L0 跨平台近期热轨迹**（按时间归并 QQ 私聊 + 所有已绑定外部平台私聊，带轻量 `[QQ]` / `[B站]` 来源前缀）+ **L0 `memory_episodes`** + **L2 索引** + `bot_self` 公开见闻 + 允许外发的 `BOT_PUBLIC` 知识库。 | 入队 `jobs(kind='a5_extract')`，`AnalyzeMemory` 读取 `channel_messages` 文本，提炼结果归属该好友统一身份域 `(qq_source_id, qq_dm_thread_id, qq_actor_id)`，`source_event_id` 追溯原网关 `event_id`；自动享受现有**夜间压缩、L3 刷新、口头遗忘**能力。 |

#### D.3 管理面板 L0–L3 多来源查询修复
* **文件**：`internal/store/admin_console.go`、`internal/transport/console_api.go`、`web/admin/src/views/MemoriesView.vue`。
* **改动**：
  * `/api/admin/memories` 新增可选参数 `source_id` / `platform`（默认 `all` 展示全部来源，可选 `qq` 或具体网关平台）；
  * **L0 查询**：不修改 QQ `conversation_messages` 视图；在 SQL 层 `UNION ALL` 联合查询：
    1. QQ `conversation_messages JOIN events`（标注 `platform='qq'`）；
    2. 网关入站 `channel_messages JOIN events JOIN sources`（标注真实 `platform`、`peer_id`、是否已绑定及绑定的 `qq_actor_id`）；
    3. 网关已确认出站 `actions JOIN outbox JOIN sources`（`status='confirmed'`，展示 Bot 回复正文/视频卡片摘要）；
    * 当管理员按某 QQ 号过滤 `subject` 时，自动一并带出该 QQ 号及其所有 `approved` 绑定外部账号的 L0 记录，完整还原跨平台对话时间线；
    * 未绑定外部账号的消息在 L0 中清晰显示来源平台与「未绑定（仅 L0 瞬时）」徽标。
  * **L1 / L2 / L3 查询**：保留按主体筛选，并支持显示 `source_event_id` 追溯的来源平台标签；未绑定账号在 L1/L2/L3 中始终无记录。

---

### 模块 E：纯文本 AI 视频总结 + 必拉热评 + 双向视频转发闭环

#### E.1 视频阅读链路（强制纯文本，禁用视觉模型，AI 总结 + 热评双必拉）
* **涉及文件**：`internal/gateway/bilicat/video.go`、`internal/gateway/video.go`、`internal/model/video_digest.go`、`internal/model/life_feed.go`、`internal/scheduler/gateway_browse.go`、`internal/qqruntime/video_inspect.go`。
* **精确执行策略**：
  1. **必拉阶段（默认首轮）**：调用 Sera `inspect_video` 时，**默认必选 `official`（B 站官方 AI 视频总结 + 分段大纲）和 `comments`（视频热评）**（只要 `video.comments` 已授予；即使有 AI 总结也**必须拉取热评**！）。
  2. **按需回退阶段**：
     * 如果首轮返回的 `OfficialSummary` 为空（`stage` 为 `absent` / `pending` / `failed`），再在剩余预算内自动补拉 `subtitle`（以及已授权的 `danmaku`）作为纯文本补充证据。
     * 如果 `OfficialSummary` 已有效且拿到了热评，**无需浪费风控额度去拉整段长字幕**，直接将「视频元数据 + 官方 AI 总结 + 分段大纲 + 精选热评（课代表/高赞前 6 条）」组装为结构化纯文本证据（可选经 `digest` 文本模型做 ≤300 字精炼，或直出结构化摘要，超时直接用官方 AI 总结 + 热评拼装降级，绝不迟发）。
  3. **全链路禁入视觉模型（硬约束）**：
     * 严禁在 `VideoContext`、B 站私信附件解析、`gateway_browse.go` 中下载或透传视频封面 `thumb`/`cover` 给 `vision` 模型；
     * 在 `internal/model/life_feed.go` 的 `summarizeLifeFeed` 中显式增加守卫：当素材 `kind == "video"` 时跳过 `life_feed.vision` 视觉调用，确保后台刷到的视频也只走纯文本 AI 总结 + 热评消化。
  4. **`VideoWorker` 短时去重缓存**：在 `VideoWorker` 维护 5 分钟 TTL 的 `BVID/AID` 内存结果缓存（带并发 singleflight），避免多人/多端短时间转发同一视频重复冲击 B 站风控。

#### E.2 Bot 转发视频给用户（双向闭环 + 渠道可选）
* **触发与分发**：
  1. **聊天中自然分享 / 用户要求转发**：
     * 当 `bot_self` 见闻（含最近刷到的 B 站视频，携带 `bvid`/`url`/`title`）或当前对话上下文中存在有效视频，且用户明确要求转发或 Bot 决定分享视频时，支持输出结构化转发意图（或经复用的 `router` 判定目标渠道）；
     * **渠道解析优先级**：用户本次显式指定（如“发我 QQ” / “B 站发我”） > 该绑定好友的 `video_forward_target` > 平台默认 `video_forward_target` > 当前会话来源（`auto`）。
  2. **两条发送路径**：
     * **选 B 站客户端转发（`client`）**：校验 B 站会话在线 + `dm.video`（或降级 `dm.text`）已授予 + 对方 `reply_to` 锚点有效 → 写入网关 `outbox(operation='send_dm_video')` → 由 `Sender(bilibili)` 调 Sera `send_dm_video` 发出并走 `get_delivery` 对账。
     * **选 QQ 转发（`qq`）**：**二次强校验** `platform_identity_bindings(status='approved')` + `qq_relations.score >= 60` + QQ 可发送策略 → 写入 QQ 原生 `outbox` 将视频标题 + 一句自然安利感想 + 规范 `https://www.bilibili.com/video/BV...` 链接发往该好友 QQ 私聊。
  3. **管理台手动测试接口与 UI**：
     * 新增 `POST /api/admin/gateway/platforms/:id/test/send-video`：入参 `{channel: "client"|"qq", video: {bvid|aid|url}, peer_id?, reply_to?, qq_actor_id?, note?}`；
     * 在 `web/admin/src/views/GatewayTests.vue` 增加「转发视频测试」卡片（支持选 B 站客户端卡片发送或 QQ 绑定好友转发，并支持用回执一键对账）。

---

## 3. 推荐实施批次与 Codex 分派顺序

建议在新对话中通过 `/orchestration` 分 4 个清晰批次推进（**Batch 1 与 Batch 2 跨仓库零冲突，可直接并行派两个 Codex Worker**；Batch 3、Batch 4 依次在 LunarVow 推进）：

| 批次 | 目标仓库 | 核心交付内容 | 依赖关系 |
| :---: | :---: | :--- | :---: |
| **Batch 1** | **Sera** | 自定义 `risk_policy` 热更新 + `limits.Manager` 动态策略 + 解耦 `dm.write` 复位连坐 + 单 peer 解除接口 + `SendDMVideo`（`msg_type=7`）+ `CircuitsView.vue` 策略表单与解锁按钮 + 单测 & 重编 UI | 独立，可与 Batch 2 并行 |
| **Batch 2** | **LunarVow** | 迁移 `00014`（`platform_identity_bindings` + `gateway_turns` + 平台设置字段）+ 多网关接入队列 `GatewayIngressQueue` + 复用 `internal/router` + 各 Worker 专属队列（`Chat` / `Video` / `Binding`）+ 每平台独立 `Outbox Sender` + `model.Gateway` `gateway_dm` 配额槽 + 修复 `router` 模型管理台/环境变量独立配置 | 独立，可与 Batch 1 并行 |
| **Batch 3** | **LunarVow** | 跨平台绑定申请/审核/解绑后端 API 与管理台 UI + 记忆分层（未绑定严格仅 L0，已绑定 ≥60 共享 L0–L3 与 `a5_extract`）+ 管理面板 L0–L3 多来源查询与展示修复 | 依赖 Batch 2 |
| **Batch 4** | **LunarVow** | 视频取证升级（**官方 AI 总结 + 必拉热评**，无总结才回退字幕/弹幕，全链路禁入 `vision` + 5 分钟去重缓存）+ Bot 双向视频转发（可选 B 站客户端 `send_dm_video` 或 QQ 绑定 ≥60 好友转发）+ `test/send-video` 管理台测试 UI + 双端 Docker 联调 | 依赖 Batch 1 & Batch 3 |

---

## 4. 必跑验证命令与验收红线

### Sera 仓库验证
```powershell
cd "E:\Document\Github\‌Sera"
go test -race -count=1 ./...
go vet ./...
cd web\ui; npm test; npm run build
# Docker 重建（docker-compose.yml 已内置默认 GOPROXY 镜像）
docker compose build sera
```

### LunarVow 仓库验证
```powershell
cd "C:\Users\MECHREVO\orca\workspaces\LunarVow\feat-Multi-platform-expansion"
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor -tags=integration ./...
# 若本地 PG 可用，补跑集成测试：
go test -mod=vendor -race -tags=integration -count=1 ./internal/qqruntime
cd web\admin; npm test; npm run build
```

### 端到端核心验收红线（缺一不可）
1. **Sera 自定义风控**：WebUI 修改每小时额度/冷却/熔断参数后立刻生效（无需重启），`/api/circuits` 显示最新额度；单陌生人触发 `21047`/`25003` 不再锁死全局 `dm.write` 复位，且可单独清除该 peer 限制。
2. **Router 模型配置**：管理台「模型配置」中 `消息路由 (router)` 可独立选择 Provider + Model、单独测试连接或选「跟随摘要」，支持 `LUNARVOW_ROUTER_PROVIDER` / `LUNARVOW_ROUTER_MODEL`。
3. **多级队列与故障隔离**：模拟某个外部平台出站超时/阻塞，另一平台收发不受影响；同一用户连续发送多条消息严格串行不抢话；网关高并发下 QQ 主聊天仍保留专属模型槽位。
4. **记忆分层与面板 L0**：
   * 未绑定 B 站号发私信 → 管理台 **L0 可见**，但 L1/L2/L3 严格为 0 且不触发 `a5_extract`；
   * 绑定一个 ≥60 分 QQ 好友并经管理员审核通过 → B 站与 QQ 共享 L0 近期轨迹与 L1–L3 长期记忆；低于 60 分审核被拒；解绑或好感度跌破 60 后立即恢复隔离。
5. **纯文本 AI 总结 + 必拉热评 + 零视觉调用**：无论视频是否有官方 AI 总结，均会拉取热评；无官方总结时自动回退字幕文本归纳；所有视频场景的 `model_calls` 中 `vision` 角色调用次数严格为 **0**。
6. **双向视频转发**：Bot 能读懂用户转发的视频，也能按所选渠道（B 站客户端 `send_dm_video` 或 QQ 绑定 ≥60 好友）主动/按需转发视频，且管理台 `test/send-video` 可逐项验证。
