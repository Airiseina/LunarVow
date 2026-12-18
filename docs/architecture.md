# 拟人化 QQ 机器人技术架构设计方案（Go + tRPC-Agent-Go + PostgreSQL）

---

## 1. 项目定位、角色边界与核心原则

LunarVow 是一个面向个人日常使用的**高度拟人化 QQ 聊天机器人**。它不是通用宿主机执行 Agent（不提供编写代码、修改宿主机文件、执行系统命令等能力），而是一个**“活在 QQ 里、具备情绪好感度、生活作息、个人见闻与社交边界的数字好友”**。

### 1.1 两类角色的功能边界

- **普通用户视角**：如同真人好友或群友。Bot 根据语境自然决定是否临时联网查资料、发送应景表情包、阅读当轮发送的 TXT/Markdown 文件、记下私聊或群聊中的口头提醒约定，并记住高好感度好友的偏好与共同经历。普通用户**零控制开关权限**，仅保留本人历史记忆的口头遗忘与隐私收紧权利。
- **管理员视角（18 页 Vue 3 单二进制管理面板 + 管理员本人非匿名私聊 `/管理` / `/bot` 命令）**：
  - 掌握负分好友/群聊的唯一解封权限、多套热切换角色人设（内置默认星奈 `sena-v3`）、多 Provider 与 9 角色模型热绑定/探测、通用合并转发推送（`POST /api/admin/push/forward`）、全局知识库管理、表情池配置与低频巡视、高分群双态节奏与主动开场配置、主动私聊配置、L0–L3 记忆检查/只读召回沙盒与 RAPTOR/Graph 运行期热开关、RSI 启停与风格版本回滚、星奈见闻池与条数配额、定时与日程、纯 NapCat 形象与空间开关/熔断恢复、外部插件平台与实时 SSE 链路日志。
  - 热点简报、外部采集等业务统一作为独立插件容器/进程通过外部插件协议 v2.4 接入；B 站（独立仓库 `Sera` / BiliCat）、抖音、百度贴吧等外部社媒平台则通过**多平台聚合网关**（详见 [多平台聚合网关架构与实施指南](multi-platform-gateway.md)）以反向 WebSocket 统一接入，QQ 始终保持原生底座直连 NapCat，主程序不硬编码具体第三方平台协议与业务采集器。

### 1.2 核心技术栈与资源约束

模型普通调用按角色独立限流，默认各 5 并发（`model.role_concurrency` / `LUNARVOW_MODEL_ROLE_CONCURRENCY`：0 使用默认，允许 1..32），QQ 聊天消费协程与之对齐。资料、空间、表情维持各角色独立低频槽，管理探测不等待业务槽。数据库连接池默认 16、允许 1..64；事务只做短状态读写。每日简报和见闻共用 `digest` 独立 64 容量 FIFO 队列，满载等待 context，不丢弃；关闭时停止接收并排空，截止时间取消任务。后续公开文章/视频解析可经 `Gateway.SubmitDigest` 投递同一 Worker，不加载私人聊天记忆。

- **语言、编排与管理端**：Go + [tRPC-Agent-Go](https://github.com/trpc-group/trpc-agent-go)（OpenAI 兼容模型适配与 `StateGraph` 状态图编排）+ Vue 3 / TypeScript / TDesign 单二进制内嵌管理面板（`//go:embed all:dist`，Cookie 会话 + Basic Auth 双认证、写操作统一 CSRF 校验、实时 SSE 链路日志）。
- **统一数据与轻量配套底座**：PostgreSQL 17（`pgvector` 向量检索、`pg_jieba` + `pg_textsearch` 中文 BM25 全文检索、L0–L3 四层记忆与状态账本）；Compose 默认配套可选的 **SeaweedFS 3.79**（256 MiB，表情与插件媒体对象存储，留空回退 PostgreSQL）与 **OpenSERP**（128 MiB，`--raw` 纯 HTTP 无浏览器备用搜索）。
- **QQ 协议接入（纯 NapCat 4.18.42）**：[NapCatQQ](https://github.com/NapNeko/NapCatQQ)（OneBot 11 反向 WebSocket `/onebot/v11/ws` 优先，兼容正向 WS；支持固定 `hostname` / `mac_address` 与 512 MiB `shm_size`）。所有聊天收发以及换头像、改个签、自定义在线状态、QQ 空间说说与好友空间互动均直连 NapCat 4.18.42 原生扩展 Action，不依赖 `onebot-qzone` 等第三方桥接。
- **全远程 API 模型策略（4 核 4G 云端红线）**：**所有 AI 模型一律通过远程 API Key 调用**（支持内网 `http://` 代理与合法 Query 参数），涵盖 7 个 LLM 角色（`chat`、`router`、`summary`、`memory_extract`、`vision`、`critic`、`digest`）与 2 个检索角色（`embedding`、`reranker`），禁止在云端 Go 服务内引入本地模型权重、Python 推理进程或无头浏览器。

---

## 2. 总体架构：面向 QQ 场景的 SuperAgent 双驱动设计

LunarVow 的核心运行时借鉴 **SuperAgent（超智能体）架构**——以 **Router–Worker 职责分离、执行上下文强隔离、PostgreSQL 权威状态账本与事务性 Outbox** 为工程基石，并针对个人 QQ 社交场景做了务实裁剪：**取消把所有后台定时任务都交由单一“总控 LLM Router”分发的冗余设计**，演进为**“实时事件引擎 + 后台定时自驱引擎”双驱动架构**。

```mermaid
flowchart LR
    QQ["NapCatQQ (OneBot 11 WS)"] --> Ingress["StateGraph 入站路由 (internal/router)"]
    Ingress --> Ledger["PostgreSQL 权威账本\n(threads / events / qq_topics / turns)"]
    Ledger -->|普通闲聊直通| ChatW["Chat Worker\n(1-3 气泡 / 记忆 / 表情)"]
    Ledger -->|疑似需联网| RouteW["Route Worker\n(jobs: chat_lookup_route)"]
    RouteW -->|签发 Ticket + Mandate| SearchW["Search Worker (StateGraph)\n(Brave -> OpenSERP 隔离检索)"]
    SearchW -->|精简摘录回交原 Turn| ChatW
    Ledger -->|高分群未@入有界队列| Sched["后台定时自驱引擎 (internal/scheduler)"]
    Sched -->|群巡检 / 主动私聊 / 群开场 / 日程节日| ChatW
    Sched -->|自主上网 / 见闻总结 / 形象与空间 / 压缩 / RSI| BgW["隔离后台 Workers\n(surf / life_feed / profile / memory / rsi)"]
    ChatW --> Outbox["Transactional Outbox\n(actions / outbox 单调回执)"]
    Outbox --> QQ
```

### 2.1 SuperAgent 核心状态机原语

系统不依赖易失的内存会话状态，而是将 SuperAgent 的编排语义固化为六组 PostgreSQL 短事务状态机原语（位于 `internal/store`）：

| 核心原语 | 落地数据表 | 核心职责与可靠性保证 |
| :--- | :--- | :--- |
| **Thread & Event Ledger** | `sources`、`threads`、`events`、`qq_ingress_keys`、`message_anchors` | 按 `logical_key` 划分私聊/群聊 `Thread`，以单调递增 `seq` 串行化事件；入站幂等去重；`message_anchors` 锚定平台消息回执 ID 以支撑引用溯源 |
| **Topic 话题软分轨** | `qq_topics`、`qq_topic_members` | 入站一次锁定话题 `topic_id`：依次按引用链（`reference`）、群内 `@` 群友（`mention`）、5 分钟词元/连贯打分（`term_match` / `continuity`）与新开话题（`start`）归轨（预留 `supplement`），支撑主对话轨与旁听背景轨物理隔离（详见第 2.4 节） |
| **Turn 回合租约与纪元** | `turns` | 部分唯一索引 `turns_one_active_per_thread` 强制同会话单活跃回合防抢话；以 `lease_owner`/`lease_until`、`fence`、`input_watermark`、`deadline_at` 与 `memory_epoch` 防止脑裂与过期投递，记忆或权限变更时可精准中止当前回合 |
| **Router & Assignment** | `event_assignments`、`jobs` | 入站先由 `tRPC-Agent-Go` `StateGraph`（[internal/router/ingress.go](../internal/router/ingress.go)）完成规范化与准入；普通闲聊零路由 Token 直接指派 `chat`；疑似联网请求入队 `chat_lookup_route`，由轻量路由模型决定直走聊天还是签发检索任务 |
| **Ticket / Mandate / WorkerState** | `tickets`、`mandates`、`worker_states`、`ticket_inputs`、`subscriptions` | 需要外部检索时由 Router 创建 `chat.lookup.v1` **Ticket** 并签发最小权限 **Mandate**（绑定 `requester`、`thread_id`、`capability` 与版本）；隔离 **Search Worker**（[internal/worker/search/search.go](../internal/worker/search/search.go) 的 `StateGraph`）按租约续期、围栏与 `checkpoint` 在事务外执行检索，仅将精简证据（`external_result`）写回并交还原对话 `Turn` 统一作答，原始杂乱网页不污染主上下文 |
| **Transactional Outbox** | `actions`、`outbox`、`audit_log`、`config_revisions` | 所有出站消息先落 `actions`/`outbox`（带 `payload_hash` 与 `idempotency_key`），发送前再次核验权限、好感度、活跃窗口与 `memory_epoch`；回执状态单调演进（超时不覆盖晚到确认），确保网络抖动不丢账、不重复结算好感度 |

> **工程红线**：PostgreSQL 事务严格限定为短状态读写与落账，所有远程 LLM、Embedding、Reranker、网页搜索、媒体下载与 OneBot WebSocket 发送均在事务外执行，并透传带明确超时的 `context.Context`。

### 2.2 双引擎调度拓扑

| 驱动引擎 | 内部路由 / 调度组件 | 下游隔离 Workers | 上下文与成本控制 |
| :--- | :--- | :--- | :--- |
| **实时事件引擎**（响应 QQ 消息） | QQ 对话 `StateGraph` 入站 Router + 轻量 `chat_lookup_route` 分流 | 聊天生成 Worker（1–3 自然短气泡、纯表情回复、图文理解、当轮文本附件只读）、云端网页搜索 Worker（Ticket 隔离、Brave → OpenSERP 降级）、表情包选图与内存先审后存去重 Worker、记忆与日程提炼 Worker | 各 Worker 上下文强隔离；普通闲聊经代码准入走 Thread 直通路径，零多余路由 Token；搜索仅将精简摘录与来源回传原聊天 Turn |
| **后台定时自驱引擎**（`internal/scheduler`） | 纯 Go 协程按各自频率、时间窗、到期水位与按类型并行消费的 `admin_triggers` 队列直接驱动，不经过 LLM 主 Router | 高分群双态参与度巡检、主动私聊与语义回访调度、高分群主动开场、统一日程/节日/生日/外部事件消费、定时自主上网、云端见闻总结、纯 NapCat 个人形象与 QQ 空间双协程、凌晨 RSI 评判与三层记忆压缩、日间增量维护、低频表情纯文本巡视 | 按类型独立并行、互不阻塞；数据库短事务仅负责租约领取与状态落账，所有外部模型/搜索/媒体/OneBot IO 均在事务外执行 |

### 2.3 严格互斥的入站消息路由与提示词隔离

消息经 `qq_ingress_keys` 幂等去重、负分封禁与 `RedlineChecker` 检查后，严格按以下优先级互斥分流，确保同一消息绝不既触发即时回复又被巡检二次回复：

1. **私聊消息 & 群聊真实 `@机器人`**：走 Thread 直通即时回复通道（同 Thread 串行防抢话），完成后保留在对话轨迹中作为背景，绝不再入群巡检队列。
2. **低分群（`< 60` 分）未 `@` 普通消息**：保持安静，不入主动队列、不调用 LLM。
3. **高分群（`≥ 60` 分）未 `@` 普通消息**：仅进入固定容量 50 条的有界队列（`qq_group_queue`，超出淘汰最旧消息正文并保留去重键），绝不走即时直通；定时巡检严格按游标水位 `checked_through` 消费未处理消息并推进水位。

- **Topic 软分轨与群聊人物/对象锚定**：采用**入站四级静态归轨 + 回合严格防误并 + 主对话轨（`main`）与旁听背景轨（`group_ambient`）物理隔离**的多阶段分轨策略（完整流程与公式见第 2.4 节）。通过事务外 NapCat 群成员名片缓存（5 分钟 TTL）与库内最新昵称（同群同名追加 `·QQ后4位`），在主对话、群背景、主动开场与记忆提炼（独立 `message_context` 字段）中统一还原 `@对象`、`[回复 姓名]` 与 Bot `[你回复 姓名]`；直接 `@`/引用触发的主轨迹隔离无关群友，状态栏与画像标题显式锚定当前发言人，配合 L0 跨期情景摘要 `memory_episodes` 防止人物混淆与注意力稀释。
- **提示词来源边界隔离**：主对话采用单一稳定 `system` 消息（激活人设核心、资料来源协议、RSI 风格规则、可用表情标签、场景规则、三档关系语气、L3 导航与会话摘要）+ 真实 `user`/`assistant` 历史 + 末尾隔离标注的 `turn_context`（L1/L2、管理员知识库、网页摘录、用户附件、运行状态栏、`<group_ambient>` 群聊背景）与当前用户消息，防外部素材注入指令。

### 2.4 实时群聊对话话题分轨与双轨隔离策略

针对 QQ 群聊常见的**多话题并发交叉、无关群友旁白插科打诨、跨长间隔引用旧消息接话以及多人同时发言导致人物归属错位**问题，LunarVow 将群聊上下文处理拆分为「入站静态归轨 → 回合并发合并防线 → 双轨历史召回（主对话轨 / 群聊背景轨）→ 下游协同与可观测性」四阶段流水线（核心实现位于 [internal/store/topics.go](../internal/store/topics.go)、[internal/store/chat.go](../internal/store/chat.go)、[internal/store/context.go](../internal/store/context.go) 与 [internal/store/social_context.go](../internal/store/social_context.go)）。

```mermaid
flowchart TD
    In["群聊消息入站 (accept / dispatch)"] --> Lock["threads 行级锁串行化 + 准入校验"]
    Lock --> Assign["assignTopic 四级静态归轨 (qq_topics / qq_topic_members)"]
    Assign -->|"1. ReplyID 命中同群消息或 Bot 锚点"| R1["basis = reference (挂接 quoted_event_id / quoted_action_id)"]
    Assign -->|"2. 群内 @ 他人 (3 分钟内有轨发言)"| R2["basis = mention"]
    Assign -->|"3. 5 分钟内 Top5 话题打分 >= 0.40"| R3["basis = term_match / continuity"]
    Assign -->|"4. 未命中或跨群引用"| R4["basis = start (新开 topic_id)"]
    R1 --> Claim["ClaimTurn 回合领取\n(仅合并 3 seq / +-2s 同人 supplement)"]
    R2 --> Claim
    R3 --> Claim
    R4 --> Claim
    Claim --> Hist["readChatHistory SQL 粗筛 Top 48"]
    Hist --> Topo["三类硬连接 (hard=true)\n5 层引用拓扑(穿冷表) / 5 分钟 @ 社交图 / 同人 120s"]
    Topo --> Social["loadSocialContext 还原 @对象 / 回复摘要 / 同名后4位消歧"]
    Social --> Gate{"mainGroupCandidate 主轨过滤"}
    Gate -->|"按触发模式筛选主轨"| ReRank["Go 端 BM25 二次重排 (Top 16 / 9000B)\n直接 @ 隔离无关群友 / 巡检保留多人群像"]
    Gate -->|"未入选主轨且近 10 分钟内"| Amb["groupAmbientRows (最多 8 条 / 120 字)"]
    ReRank --> MainOut["主对话轨 (Track=main -> 真实 user/assistant 历史)"]
    Amb --> AmbOut["群聊背景轨 (Track=background -> 末尾 <group_ambient> 不可信边界)"]
```

#### 阶段一：入站四级静态归轨与不变式（`assignTopic`）

1. **准入与一次性锁定不变式**：
   - 群聊真实 `@机器人`（文本或含 `image`/`mface`/`face` 媒体段）在 `dispatch()` 内调用 `assignTopic()`，同时清除同群更早 `qq_observed` 待回复标记并触发 `activateGroup()` 激活活跃参与窗口；高分群未 `@` 旁听消息（`m.Observed`，含文本或 `image`/`mface`，纯空文本 `face` 不入队列）同样在入站短事务内归轨并入 50 条 `qq_group_queue`，若命中引用 Bot 已确认回复（`quoted_action_id IS NOT NULL`）则同步激活群活跃窗口。
   - 入站事务通过 `INSERT INTO threads ... ON CONFLICT DO UPDATE` 持有会话行级锁；`qq_topic_members` 以 `event_id` 为主键，一经写入永久固定，确保跨待处理排队、异步联网检索（`chat.lookup.v1`）与服务重启后话题归属不漂移。
2. **四级优先级决策树**：

| 优先级 | 归属类型（`basis`） | 判定条件与时间窗 | 数据库约束与兜底行为 |
| :--- | :--- | :--- | :--- |
| **1** | `reference` | `ReplyID != ""` 时，调用 `resolveTopicReference` 在同 `source_id` + `thread_id` 且 `e.seq < trigger.seq` 内检索 `qq_messages.platform_message_id` 与 Bot 已确认回复锚点 `message_anchors`（`outbox.status='confirmed'`） | 排除匿名消息、隐藏事件（`memory_hidden_events`）、未成功检索的非 `chat` 分配及歧义多行结果；若原消息尚无话题，先以 `ref.eventID` 补建 `start` 话题再挂接；跨群引用因 `thread_id` 不一致降级新开话题；表约束强制 `(basis='reference') = (quoted_event_id IS NOT NULL)` 及 `quoted_action_id` 必伴随 `quoted_event_id` |
| **2** | `mention` | 群消息包含非 Bot 自身的 `at` 段时，在同群过去 **3 分钟**（`interval '3 minutes'`、`e.seq < trigger.seq`、未隐藏）查找被 `@` 群友最近一条已有 `topic_id` 的发言 | 按消息段顺序命中首个有效对象即并入其 `topic_id` |
| **3** | `term_match` / `continuity` | 聚合过去 **5 分钟**（`interval '5 minutes'`）内最近活跃的最多 **5 个**话题（每话题截取前 240 字），计算多因子分数（门槛 `>= 0.40`） | `TopicScore = 0.45×overlap + 0.10×exp(-Δt_topic/180s) + 0.45×exp(-Δt_own/120s)`；`overlap` 由 `memory.TopicTerms` 提取归一化中文相邻双字与 ≥ 4 字符含字母词元（剔除“一下/什么/请问/谢谢/补充”等虚词）按 `shared / len(currentTerms)` 计算；命中且 `overlap > 0` 记 `term_match`，否则记 `continuity`（同人短时连贯补充） |
| **4** | `start` | 以上均未命中 | 以当前 `event_id` 自身创建新 `qq_topics` 记录并记 `basis = 'start'`（Schema 枚举另预留 `'supplement'` 供同人显式补充合并契约） |

#### 阶段二：回合领取并发合并防线（`ClaimTurn`）

- 私聊允许同一说话人在同话题下连续合并最多 `12` 个 `seq` 的排队消息；**群聊严格收紧合并边界**，避免并发多人群聊消息被吞并成单次回复：
  - 非主动、非联网回执的群 `@` 回合仅允许合并连续最多 **3** 个 `seq` 内、**同发言人**、**同非空 `topic_id`**、**`basis = 'supplement'`** 且接收时间差在 **`±2 秒`** 以内的后续待处理消息；普通同话题连发或不同群友发言保持独立回合处理。
- 群聊待处理消息自带防积压过期回收：常规 `@` 触发消息超过 **180 秒**、旁听选中（`qq_observed`）消息超过 **120 秒** 自动退出待处理状态。

#### 阶段三：主对话轨（`main`）与群聊背景轨（`group_ambient`）双轨拆分

1. **三类硬连接拓扑构建（`readChatHistory`）**：
   - 群聊默认热窗口为触发前 **10 分钟**，但进入以下任一硬连接集合的消息标记为 `hard = true`，且 **`topology` 成员直接穿透 10 分钟窗口限制**：
     - **5 层引用拓扑树（`topology` 递归 CTE）**：从当前触发事件出发（`depth = 0`），沿 `qq_topic_members.quoted_event_id`、`qq_messages.reply_to_message_id` 与 Bot 已确认 `message_anchors` 向上递归溯源最多 **5 层**（`walk.depth < 5`）并带路径数组防环，自动穿透 `conversation_messages_cold` / `conversation_replies_cold` 冷归档表；
     - **5 分钟显式 `@` 双向社交图（`social` CTE）**：纳入触发前 **5 分钟** 内所有 `@机器人` 的群消息，以及被当前触发消息 `@` 的群友（排除 Bot 自身）在同时间窗内的发言；
     - **120 秒同发言人连贯窗**：当前触发者在最近 **120 秒** 内的同群发言。
2. **两阶段排序与主轨硬过滤（`mainGroupCandidate`）**：
   - **SQL 粗筛（Top 48）**：按「当前触发消息 > `topology` > `social` > 同发言人 120s > 综合分（`0.35*同话题 + 0.20*同发言人 + 0.25*exp(-Δt/900s) + 0.20*子串匹配`）」截取最多 48 条候选。
   - **社会关系还原（`loadSocialContext`）**：事务外结合 NapCat 群名片缓存（5 分钟 TTL）与库内最新非匿名昵称（同群同名自动追加 `·QQ后4位` 消歧），还原 `@对象`、`[回复 姓名: "30字摘要"]`、Bot `[你回复 姓名]` 及表情/图片语义标注。
   - **主轨硬过滤（`mainGroupCandidate`）**：按 `proactive || trigger || quoted || hard || sameTopic || sameActor` 准入。**直接 `@`/引用触发（`proactive=false`）时，与当前话题、当前发言人、引用拓扑及 `@` 社交图均无关的旁边群友发言会被彻底踢出主对话轨**；而高分群巡检旁听（`proactive=true`）保留近 10 分钟多人群像，供模型判断是否自然插话或输出「保持沉默」。
   - **Go 端 BM25 二次重排与裁剪**：对主轨候选以 `retriever.KeywordScores`（归一化 `BM25 / (1 + BM25)`）替换 SQL 粗筛子串匹配项，按公式：

     $$\text{MainTrackScore} = 0.35 \times \mathbb{I}[\text{同话题}] + 0.20 \times \mathbb{I}[\text{同发言人}] + 0.25 \times e^{-\frac{\Delta t}{900\text{s}}} + 0.20 \times \frac{\text{BM25}}{1+\text{BM25}}$$

     按「触发消息 → `hard` → `MainTrackScore` 降序」截取最多 **16** 条，再按 `seq` 正序排列并受 **9000 字节**预算控制，以 `[发言人 HH:MM]: ...` 写入主对话历史（`Track = "main"`）。
3. **旁听背景轨（`group_ambient`）物理隔离**：
   - `groupAmbientRows` 选取同群近 **10 分钟**、截止水位 `greatest(t.Watermark, checked_through)` 内**未入选主对话轨**的最新 **8** 条非匿名、非负分、未隐藏消息（单条截断 120 字，同步经过 `renderSocial` 还原 `@`/`回复`），封装进 `<group_ambient source="group_recent" trust="untrusted">` 并置入 `AssembleChat` 末尾 `【群聊近期背景】`。
   - 系统提示词（`prompt.Sources`）与背景结构强制将 `group_ambient` 与真实 `user`/`assistant` 主对话历史物理隔离，明确约束“仅用于感知旁听气氛，绝不把背景中他人言行归属到当前发言人”。

#### 阶段四：冷话题回溯、人物锚定与下游闭环

- **同话题冷历史回溯（`summarizeTopic`）**：在非主动私聊场景，当当前消息带有引用或命中回溯关键词（“上次/之前/前面/当时/后来/改到/原话/怎么说的/那次/那时/进展/还记得”）时，以 `coldBefore = hot.firstSeq` 从同一 `topic_id` 下读取早于热历史窗口的最多 **6** 条记录（含冷归档表，单条裁剪 140/240 字符），作为「较早的同话题摘录」注入 L2 记忆区，避免拉长主轨历史。
- **人物与对象显式锚定**：`buildStatusBar` 注入当前发言人、关系档位、触发来源（`被 @` / `引用接话` / `群巡检主动旁听`）与 `socialDirection`（`@你` / `回复你` / `@他人` / `回复他人` / `群内公开发言`）；`AssembleChat` 将群聊 L3 画像标题锚定为 `【关于当前发言人·姓名】`；`memory_extract` 通过独立 `MessageContext` 与原消息后 10 分钟正序 `GroupActivity`（引用原消息标 `[回复原消息]`）保持人物指向无误。
- **下游巡检、开场、情景打包与沙盒透视**：
  - **高分群参与度打分（`inspectGroup` / `ScoreGroupCandidate`）**：延续 Bot 近 10 分钟刚参与的同 `topic_id`（`+25`）、引用 Bot 回复（`+45`）；若同 `topic_id` 或直接引用已出现有效非水回答（`groupQuestionAnswered`，`-40`）、引用他人非 Bot（`-35`）、点对点 `@` 他人（`-35`）或近 5 分钟非指向 Bot 消息呈现 A–B–A 交替互聊（`TwoPartyChatter`，`-20`）则大幅降权。
  - **高分群主动开场（`qq_group_open`）**：由 `scheduledGroupBackground` 独立读取近 6 条群公开发言作为 `group_ambient`（无个人记忆召回），绝不入 `qq_group_queue` 或推进 `checked_through`。
  - **L0 跨期情景与夜间压缩**：`RunEpisodeBatch` 按 `topic_id` 聚合同话题消息，当累积满 **8 条** 或 **≥ 2 条且最后发言静默超过 10 分钟** 时自动打包至 `memory_episodes`（群聊固定 `GROUP_ONLY` + `chat_shareable`，记录 `participant_ids`）；夜间压缩 `scopeItems` 联表 `qq_topic_members` 携带 `topic_id` 生成 `topic_summaries`。
  - **召回沙盒全链路诊断**：管理台「记忆空间 → 召回沙盒」通过 `DiagnoseRecall` 复现真实主轨与背景轨查询，在 `l0_hot` 中逐条展示 `主对话轨 (main)` / `群聊背景 (background)`、`topic_id` 与 `拓扑链 (in_topology)` 命中标记。

---

## 3. 拟人化社交体系：好感度引擎、统一主动唤醒与自主生活

### 3.1 好感度状态机与幂等规则（纯 Go + PostgreSQL 短事务）

好感度分值、每日额度、冷却时间与群双态窗口均由纯 Go 代码与 PostgreSQL 事务精确维护，绝不由大模型估算：

| 规则维度 | 执行逻辑 |
| :--- | :--- |
| **初始分数** | 新好友固定 **5 分**；新群聊按 `5 + floor(55 × 群内 ≥60 分好友数 / 除 Bot 外群成员数)` 动态计算（范围 5–60 分；名单暂不可用先取 5 分并首次补算一次，人工设分后停止补算） |
| **正向加分** | 有效聊天回复确认送达后 **+1 分**，北京时间自然日上限 **+5 分**，30 秒防刷冷却；群聊中仅当发言者经 NapCat 好友缓存确认为 QQ 好友时同步累加个人好感分（与私聊共用日上限，非好友不加个人分） |
| **负向扣分** | 轻度红线在 `≥ 60` 分好友或群聊中 **记 0 分**，低于 60 分 **-1 分**；重度违规无论分数多高一律 **-10 分**（群内非好友重度违规同步记入个人负分流水并优先拦截该发言人） |
| **负分隔离（`< 0` 分）** | Go 代码层直接拦截丢弃，**零大模型调用**；仅限管理员手动解封，不自动回暖 |
| **60 分分水岭** | 好友 `≥ 60` 分解锁跨会话长期记忆、主动私聊与 QQ 空间好友互动；群聊 `≥ 60` 分解锁有界队列双态参与与群主动开场 |
| **幂等保护** | 所有分数变动同事务写入 `affinity_ledger`（唯一键 `(platform_msg_id, target_type, target_id, change_reason)`，`INSERT ... ON CONFLICT DO NOTHING`），超时重推绝不重复计分 |

### 3.2 高分群双态参与窗口（响应式插话）

针对 `≥ 60` 分且未静默的高分群，采用 **「巡检等待间隔（`next_check_at`）↔ 活跃参与回复窗口（`active_until`）」双态节奏**（60–100 分时间曲线、微防抖秒数与参与度门槛支持面板热调）：

- 被真实 `@`、群友引用回复 Bot 消息或巡检间隔到期后进入活跃窗口。
- 窗口内对游标水位之后的未处理消息执行微防抖聚批 + 纯 Go 多维参与度打分（熟人好友加权、引用 Bot 回复 `+45`、延续 Bot 近 10 分钟同 `topic_id` `+25`、兴趣命中加权；同话题或直接引用已有有效回答 `groupQuestionAnswered -40`、他人点对点互 `@ -35`、引用他人 `-35`、A–B–A 二人交替互聊 `TwoPartyChatter -20`、近期发言密度动态软衰减，不设单窗口固定回复条数硬上限）。
- 达标候选带多人群像上下文交由 `chat` 模型自主决定自然接话或输出精确「保持沉默」。

### 3.3 统一主动聊天与自驱唤醒体系（私聊 + 群聊）

所有主动聊天与定时唤醒由 `internal/scheduler` 独立驱动，合成事件（`qq_dm_open`、`qq_group_open`、`qq_schedule_fire`）复用主聊天生成与 `outbox` 送达确认链路，绝不进入群巡检队列或推进 `checked_through`：

1. **主动私聊（`qq_dm_open`）**：
   - 受部署开关 `LUNARVOW_QQ_PROACTIVE_DM` 与面板 `proactive_dm_config.enabled` 共同控制；配置北京时间作息窗（支持跨零点）、全站日上限、2 分钟全局间隔、最短静默、60/80/90 分三档冷却及持久化随机延迟。
   - 优先消费 `proactive_followups` 中的到期语义回访（含私聊未来事件/情绪关切及高分群内好友被刷屏冷落时的 `group_spillover` 溢出关切），无到期回访时按亲密度、静默时长、个人活跃时段与近 30 分钟高分群冒泡做概率心跳。
   - 确认送达后首次未回冷却翻倍，连续两次未回自动挂起（`proactive_suspended=true`），好友再次私聊或管理员重置后恢复。
2. **高分群主动开场与沉默复查（`qq_group_open`）**：
   - 由面板 `proactive_group_config.enabled` 单开关控制，参数与主动私聊对齐（作息窗、日上限、2 分钟间隔、最短静默、三档冷却与随机延迟、概率心跳）。
   - **不设连续未回挂起**，完全按正常冷却周期持续评估；到期后携带近期群背景与新鲜公开见闻交由 `chat` 模型决定暖场或保持沉默，确认送达后回落至 2–5 分钟巡检等待。
3. **对话内约定提醒与自主微定时（`bot_schedules`：`reminder` / `self_timer`）**：
   - 复用 `memory_extract` 同步提取或取消当前会话的提醒、自主微定时与本人纪念日（含每人每会话待提醒上限）。
   - `reminder` 不占主动日上限、不计私聊疲劳、跳过主动挂起与作息冷却（仅守负分、群静默与禁用边界）；群聊提醒自动组装真实 OneBot `at` 段 `@发起人`，模型沉默时兜底补发简短提醒。
4. **公历/农历节日、记忆生日与外部见闻唤醒（`festival` / `birthday` / `external_event`）**：
   - 内置纯 Go 公历/农历日历引擎（1900–2100 年数据表，含闰月与廿九/三十除夕处理），每日扫描内置节日（支持零点至 00:30 穿透作息窗）及 `memory_anniversaries` 生日/纪念日（严格仅发本人私聊）。
   - 外部插件上报 `trigger_event=true` 且总结兴趣分 ≥ 8 的公开见闻，经本地 BM25 匹配 ≥ 60 分好友的 `chat_shareable` 记忆（最多 3 人）及近 24 小时活跃高分群（最多 2 群），错峰 2–20 分钟发起分享，全站每日触发条数受 `life_feed_config.external_event_daily_limit` 控制。

### 3.4 统一见闻池、自主上网、表情池与纯 NapCat 形象维护

1. **统一热态见闻池（`bot_life_feeds`）与云端大脑总结**：
   - 外部插件（`life_feed` 授权）与云端自主上网采集的公开原始素材统一异步落入 `bot_life_feeds`（免外部插件配置 LLM API Key）；后台默认 5 个消费者每 30 秒（或入库/手动即时唤醒）领取并持续排空待处理见闻，在事务外经独立内容解析 Worker 调用可选 `vision` 与 `digest`（未绑定/disabled 时跟随 `summary`，`purpose=memory`）结合激活人设打分（1–10）并生成客观摘要与第一人称感受。
   - 达到晋升门槛且具长期价值的条目写入 `user_memories(subject='bot_self', visibility='BOT_PUBLIC', visibility_level='chat_shareable', thread_id=NULL, admin_curated=false)`，不自动污染管理员全局知识库（仅支持管理员在面板手动精选晋升）。
   - 管理员可在面板热调四项见闻条数参数：单次自主上网带回条数（`surf_items_per_run`）、主动发言参考条数（`chat_context_limit`）、形象空间参考条数（`profile_context_limit`）与每日外部见闻主动分享上限（`external_event_daily_limit`）。
2. **定时自主上网探索（`internal/worker/surf`）**：
   - 每日在配置作息窗内持久化随机槽位（`bot_surf_runs`），支持管理员在面板热调兴趣模式（`mixed`/`custom_only`/`persona_auto`）、自定义兴趣列表与排除话题，结合当前北京时间年份/季度与近期避重标签生成搜索词；经 Brave → OpenSERP 检索并严格校验公网 IP 读取前 256 KiB 正文（最多抽取 700 字）、公网图片 URL 及发布时间，入库见闻池并做时间比对，同时将上网图片经高门槛视觉审图筛选后沉淀至头像候选库。
3. **表情包公共池与低频巡视（`internal/worker/sticker`）**：
   - `origin_asset_key` + `content_sha` 双重去重；自动候选仅保留来源引用，在内存完成下载、保留动画帧清洗与单次 `vision` 鉴图（默认预算 `2048` tokens / `1` 次 / `40s`，外层总超时 `60s`），达标后才落盘 PG/SeaweedFS 公共池；未通过留 30 天拒收指纹；手工收藏豁免自动淘汰。
   - **零额外模型调用的媒体区分与出站选图**：结合 `face`/`mface`、`sub_type`、`emoji` 字段、`summary`、GIF 字节与本地就绪素材命中自动区分表情包与普通图片（`user` 侧标注 `[表情包]` / `[表情包（语义）]` / `[图片]`，`assistant` 历史已发表情统一渲染为标准协议 `[[sticker:标签]]` 防占位文本泄露）；选图支持分词/情绪同义词分层匹配与近期复用降权，常规冷却 35 秒，纯图、索图或对方发表情包/斗图免冷却，并同步覆盖主动开场与日程场景。
   - 每日 `03:00–05:00` 按周期执行低频纯文本巡视（单次 `summary` 调用，不下载图片、不重调 `vision`），结合人设、兴趣与使用频次淘汰低质与同质重复素材。
4. **纯 NapCat 4.18.42 个人形象维护与 QQ 空间（`internal/worker/profile`）**：
   - 复用 [internal/napcat/client.go](../internal/napcat/client.go) 的 `Client.Send` 直连原生 Action（`set_qq_avatar`、`set_self_longnick`、`set_qq_profile`、`set_diy_online_status`、`set_qzone_profile`、`send_qzone_msg`、`get_qzone_feeds`、`get_qzone_msg_list`、`like_qzone`、`comment_qzone`，参数契约见 [napcat-actions.md](napcat-actions.md)），各动作拆分独立提示词（说说去总结味、个签独立分享好句、资料由 Bot 自主更新），测试支持 `direct` / `ai` 双模式；全局流零命中时可对最多 5 位 ≥ 60 分好友定点补拉且单人失败不触发熔断。
   - 资料/头像与 QQ 空间分别运行独立协程、短事务锁、模型并发槽、频控账本与**双独立风控熔断器**（明确风控或连续失败 2 次即熔断对应子模块并私聊告警管理员，绝不波及主聊天）。
   - 头像候选库独立管理（`bot_profile_assets`，自动收录上限 1–10 张、默认门槛 `avatar_min_score=8`、支持自定义周期定期清理且手工上传豁免）；好友空间互动仅限当前 QQ 好友且 ≥ 60 分，带可配置随机延迟与已读去重，SQL 层无 `private_only` 分支，近 24 小时新动态可复用现有主动私聊开关触发外部事件驱动回访（不受普通防骚扰冷却/挂起阻塞，送达后重置常规冷却）；成功更换头像、个签、个人/空间资料或发说说同事务回写 `bot_self` 情景记忆。

---

## 4. 四层记忆（L0–L3）、混合检索与压缩维护

### 4.1 四层存储映射

| 层级 | 核心职责与保存内容 | PostgreSQL 落地表 / 视图 |
| :--- | :--- | :--- |
| **L0 原始与情景层** | 原始对话轨迹（热表 + 冷归档表）与跨期情景摘要 | `conversation_messages`（整合 `qq_messages`/`outbox` 与冷归档表）、`memory_episodes` |
| **L1 摘要与原子层** | 去噪聚类话题摘要 + 四种格式长期记忆（`simple_note`/`enhanced_note`/`json_card`/`advanced_json_card`）与三类记忆（`procedural`/`episodic`/`semantic`） | `topic_summaries`、`user_memories`（冷表 `user_memory_cold`；`subject='bot_self'` 承载公开见闻与自身记忆） |
| **L2 知识地图与网络层** | RAPTOR 语义摘要树（`pgvector` + HNSW）+ 轻量实体关系边表（递归 CTE 多跳查询），支持面板 `memory_runtime_config` 独立热开关 | `raptor_summary_nodes`、`memory_graph_edges` |
| **L3 元数据导航层** | 开局直接注入上下文的轻量画像导航与专属称呼 | `user_persona_nav` |

### 4.2 隐私隔离、知识库分流与压缩检索

- **双门槛与 SQL 硬过滤**：仅 ≥ 60 分好友沉淀与使用个人跨会话长期记忆（低于 60 分跳过远程向量与重排调用）；群聊检索与查看记忆在 SQL 层强制过滤 `visibility_level = 'chat_shareable'`，严禁泄露 `private_only`。用户可随时口头遗忘或收紧历史记忆（含降分至 0–59 分），触发器精准撤销关联 L2/L3 派生数据及关联日程/纪念日。
- **混合检索与降级**：结合中文 BM25（`pg_jieba` + `pg_textsearch`）、向量余弦检索（`pgvector`）、RRF 融合与可选远程 Reranker；缺少向量或远程异常时自动回退关键词召回，L3 画像仍可独立刷新。`raptor_enabled` / `graph_enabled` 关闭时对应远程调用严格为 0。
- **管理员全局知识库 vs. 用户附件**：`memory_collections.scope='BOT_PUBLIC'` 文档仅限管理员上传（256 KiB TXT/Markdown，按标题/段落切为目标 450、上限 650 字符并保留 80 字符重叠，可选 `summary` 摘要增强与批量向量，聊天按 BM25/向量 RRF 注入 Top 3 / 约 1800 字符）；普通用户发送的 TXT/Markdown 文件仅在当前 Turn 阅读，严禁自动导入全局知识库。
- **凌晨压缩与日间增量维护**：北京时间 `03:00–05:00` 按水位线执行四维显著性打分筛选 → 余弦聚类摘要并将原文/卡片下沉冷表 → 刷新 L3 导航及可选 L2 树/图；日间按脏计数执行轻量增量维护；管理面板提供无副作用的分层只读召回沙盒。

---

## 5. RSI 回复质量评判与风格进化

RSI 模块与实时聊天主链路解耦（默认关闭，详见 [rsi.md](rsi.md)）：
- 每日 `03:00–05:00` 在记忆压缩前按预算抽样评判已确认送达且过观察期的回复，区分负/正/中性客观反馈，使用独立 `critic` 角色打分。
- 个体相处经验以 `procedural` 记忆沉淀至原会话权限域；跨用户共性问题累积足够不同源事件证据后，通过去敏二次归纳生成全局风格规则（最多 5 条、300 字），支持面板启停、手动批次与版本回滚。
- 可选在线主动快评（`proactive_gate`）仅对非 `reminder` 的主动发言初稿做轻量把关，不触碰普通私聊与群 `@` 即时回复。

---

## 6. 外部插件平台、纯标准库 Go SDK 与 4C4G 协同部署

### 6.1 4 核 4G 云端常驻与本地可选协同

| 运行位置 | 常驻组件 | 内存预算与职责 |
| :--- | :--- | :--- |
| **4C4G 云服务器** | NapCatQQ 4.18.42（≤ 1 GB）+ Go 核心主进程（≤ 512 MB）+ PostgreSQL 17（≤ 1200 MB）+ 可选 SeaweedFS 3.79（256 MB）+ 可选 OpenSERP `--raw`（128 MB） | 24 小时承载 QQ 聊天、好感度、四层记忆、自主上网、统一日程/节日/主动调度、NapCat 形象与空间维护、18 页管理面板与外部插件网关 |
| **本地电脑（可选）** | 基于 `sdk/external` 的 **`pull` 模式独立 Go 插件**（如本地热点简报、家庭 IP 采集类插件） | 通过 `pull` 30 秒反向心跳直连云端，**免 FRP 内网穿透、免插件侧配置 LLM API Key**；离线时心跳中断自动跳过零积压，不影响云端核心服务 |

#### QQ 好友的视频分享

跨平台转发在 `internal/gateway` 校验绑定，本人 QQ 私聊可直接选片。两者及定时私聊分享均经 QQ 原生 outbox。事务内保存目标、视频参数与可读文本，策略检查、历史和检索仍使用文本。事务外由 `internal/qqruntime` 请求 NapCat 生成[原生小程序卡片](multi-platform-gateway.md#bilibili)，单独发送并按同一 action 结算。普通文字和群聊保持各自的气泡流程。

### 6.2 外部插件平台 v2.4 与 `sdk/external`

详见 [外部插件协议 v2.4 与纯 Go SDK 规范](plugin-protocol.md) 与 [sdk/external/README.md](../sdk/external/README.md)：
- **双模接入与细粒度权限**：支持 `pull` / `http` 接入与单插件独立 Scoped Bearer Token；数据库严格分离 Manifest 声明的 `capabilities` 与管理员实授 `granted_capabilities`（`/register` 不可覆盖防自提权），涵盖 `pull_read`、`push_forward`、`llm_digest`、`life_feed`、`profile_write` 与 `chat_tool`。所有声明动作的插件均可配置每日最多6个北京时间定时动作槽位，后台每30秒在短事务中原子占位，再在事务外调用通用动作（HTTP直调或pull入队）。`llm_digest`只处理插件自带提示词与公开素材，复用面板digest模型，不加载个人聊天记忆或画像；内容规则与排版由插件负责。`pull_read`继续供自主上网读取公开素材。托管/容器插件自动取得Scoped回连凭据，回连地址由 `LUNARVOW_PLUGIN_CALLBACK_URL` 指定。
- **动态配置表单与轻量化观测**：支持 `string`/`text`/`int`/`float`/`bool`/`time`/`select`/`secret`/`list`/`object` 完整 Schema、排序、折叠分组与字段级嵌套校验标红；心跳可选上报最近 15 行脱敏日志并在管理台折叠查看。
- **零第三方依赖 Go SDK（`github.com/Airiseina/LunarVow/sdk/external`）**：内置强类型 Schema Builder、双模 `Runner`、原子命令防重持久化、脱敏环形日志处理器 `RingLogHandler` 与云端能力客户端（`Digest` / `Push` / `ReportLifeFeed` / `RequestProfileAction` / `HasCapability`）。

### 6.3 多平台聚合网关（QQ 原生底座 + 外部社媒无头客户端）

详见 [多平台聚合网关架构与实施指南](multi-platform-gateway.md)：
- **职责边界**：QQ 继续作为原生个人社交底座直连 NapCat，不经过聚合网关；B 站（已独立实现的无头客户端 `Sera` / `bilicat.v1`）、抖音、百度贴吧等外部平台通过 `internal/gateway/`（外层协议驱动 `bilicat.v1` + 通用 `channel.v1` / 内层统一聚合中枢 `Hub`）以反向 WebSocket 接入云端，免 FRP 且零 LLM/记忆下沉。
- **动态发现与频率调度**：外部客户端握手自动上报平台元数据、声明能力与巡航配置 Schema，管理员在后台按平台实授能力（声明与实授严格分离），并独立配置各平台的私信开关及**刷视频/刷帖子频率、单次条数与作息窗**；后台纯 Go 调度器拉取的公开内容汇入 `bot_life_feeds(origin='gateway')` 经 `digest` 独立 5 并发队列晋升 `bot_self` 公开记忆，各平台私信仅读取同源 L0 与 `bot_self`，严禁跨源泄露 QQ `private_only` 隐私。
