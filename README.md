# LunarVow

LunarVow 是一个面向 QQ 好友私聊与群聊的**高度拟人化个人数字好友机器人**，基于 **Go 1.26 + [tRPC-Agent-Go](https://github.com/trpc-group/trpc-agent-go) + PostgreSQL 17 + Vue 3 单二进制管理面板** 构建，专为 **4 核 4G 云服务器** 低资源常驻场景设计。

LunarVow 专注于像真人好友一样聊天、建立关系、拥有长期记忆、生活节奏、个人见闻与 QQ 空间日常，并采用轻量级 **SuperAgent 双驱动内核** 与 **L0–L3 四层隐私隔离记忆体系** 保证高并发下的稳定性与拟人体验。

---

## 一、SuperAgent 双驱动架构与各 Worker 职责

LunarVow 借鉴 **SuperAgent（超智能体）** 的核心工程范式——**Router–Worker 职责分离、执行上下文强隔离、PostgreSQL 权威状态账本与事务性 Outbox**，并针对个人 QQ 场景做了务实裁剪：**取消把所有后台任务塞进单一“总控 LLM Router”的冗余链路**，演进为**“实时事件引擎 + 后台定时自驱引擎”双驱动架构**。

```mermaid
flowchart LR
    QQ["NapCatQQ (OneBot 11 WS)"] --> Ingress["StateGraph 入站路由 (internal/router)"]
    Ingress --> Ledger["PostgreSQL 权威账本\n(threads / events / qq_topics / turns)"]
    Ledger -->|普通闲聊直通| ChatW["Chat Worker\n(对话生成 / 气泡 / 配图)"]
    Ledger -->|疑似需联网| RouteW["Route Worker\n(jobs: chat_lookup_route)"]
    RouteW -->|签发 Ticket + Mandate| SearchW["Search Worker (StateGraph)\n(Brave -> OpenSERP 隔离检索)"]
    SearchW -->|精简摘录回交原 Turn| ChatW
    Ledger -->|语义分析队列| MemExtW["Memory Extraction Worker\n(记忆 / 隐私 / 日程 / 回访)"]
    Ledger -->|媒体候选| StickerW["Sticker Worker\n(先审后存 / 去重 / 巡视)"]
    Ledger -->|高分群未@入有界队列| Sched["后台定时自驱引擎 (internal/scheduler)"]
    Sched -->|群巡检 / 主动私聊 / 群开场 / 日程节日| ChatW
    Sched -->|自主上网 / 见闻总结| LifeW["Surf & LifeFeed Workers\n(公开冲浪 -> 云端大脑总结)"]
    Sched -->|形象维护 / QQ空间| ProfileW["Profile & QZone Worker\n(双协程 + 双独立熔断)"]
    Sched -->|凌晨压缩 / 质量评判| NightW["Memory Compression & RSI Workers\n(L0-L3 压缩 / 风格进化)"]
    ChatW --> Outbox["Transactional Outbox\n(actions / outbox 单调回执)"]
    Outbox --> QQ
```

### 1.1 SuperAgent 核心状态机原语

系统不依赖易失内存会话，而是通过 PostgreSQL 短事务维护六组核心原语（所有外部模型/搜索/媒体/OneBot IO 严格在数据库事务外执行）：

- **Thread & Event Ledger**（`threads` / `events` / `qq_ingress_keys` / `message_anchors`）：按 `logical_key` 划分会话线程，单调 `seq` 串行化入站事件，配合幂等键防重与消息锚点溯源。
- **Topic 软分轨与群聊双轨隔离**（`qq_topics` / `qq_topic_members`）：入站持有会话锁一次性完成四级归轨（引用链 `reference` → 3 分钟 `@` 群友 `mention` → 5 分钟多因子 `term_match`/`continuity` → 新开 `start`，预留 `supplement`），群 `ClaimTurn` 严控仅合并 3 seq / ±2s 的显式 `supplement`；在线召回经 5 层引用拓扑树（可穿透冷表）、5 分钟 `@` 社交图、120 秒连贯窗与 SQL+Go BM25 二次重排（同话题 `0.35` + 同发言人 `0.20` + 15 分钟指数衰减 `0.25` + BM25 `0.20`），严格拆分 **主对话轨 (`main`)** 与 **群聊背景轨 (`group_ambient`)**，并衔接冷话题回溯与 L0 情景打包（详见 [技术架构设计方案](docs/architecture.md)）。
- **Turn 租约与纪元**（`turns`）：部分唯一索引确保同会话单活跃回合防抢话；以 `lease` / `fence` / `deadline_at` / `memory_epoch` 防脑裂、防过期投递，记忆或权限变更时精准中止在途回合。
- **Ticket & Mandate**（`tickets` / `mandates` / `worker_states`）：外部联网检索通过签发带最小权限的 `Mandate` 与可续期检查点 `worker_states` 隔离执行，防止外部任务阻塞或污染会话。
- **Transactional Outbox**（`actions` / `outbox`）：出站消息经 `payload_hash` 与 `idempotency_key` 落账，发送前二次校验好感度、窗口与记忆纪元，回执状态单调演进（超时绝不覆盖晚到确认）。

### 1.2 各 Worker 职责详解

| Worker | 代码位置 | 驱动方式 | 核心职责 | 上下文隔离与容错边界 |
| --- | --- | --- | --- | --- |
| **Ingress Router（入站状态图）** | `internal/gateway/` | Sera 与通用平台接入、私信、视频取证和转发，QQ 消息仍由 NapCat 收发 |
| `internal/router/`、`internal/workflow/` | 实时事件（OneBot WS） | 基于 `tRPC-Agent-Go` `StateGraph` 完成消息规范化、幂等去重、负分/红线准入与严格互斥分流（私聊/群 `@` 直通、低分群静默、高分群未 `@` 入 50 条有界队列） | 仅做确定性代码路由与短事务入库，零 LLM 调用 |
| **Route Worker（联网分流）** | `internal/qqruntime/`（`routeLoop`）、`internal/store/routes.go` | 实时按需（`jobs: chat_lookup_route`） | 仅对含实时信息查询特征的消息调用轻量 `router` 模型，决定直走普通聊天或签发 `chat.lookup.v1` Ticket | 普通闲聊直接跳过（零多余路由 Token）；超时或失败自动平滑降级为普通聊天 |
| **Search Worker（云端公开检索）** | `internal/worker/search/` | 实时异步（领取 `tickets`） | 基于 `StateGraph` 执行 Brave Search → OpenSERP `--raw` 自动降级检索，提取结构化标题、摘要与来源链接 | 与对话历史完全隔离；带租约续期、围栏校验与取消监听；完成后仅将精简摘录回交原 `Chat Turn` 统一作答，原始网页不污染主上下文 |
| **Chat Worker（主对话生成）** | `internal/worker/chat/`、`internal/store/context.go` | 实时事件 + 主动/日程合成事件 | 负责单 `Thread` 串行回复生成：组装稳定人设 `system` + 真实历史 + 隔离标注的 `turn_context`（L0–L3 记忆、知识库、搜索摘录、图片视觉、当轮文本附件、动态状态栏），输出 1–3 条自然短气泡或纯表情 | 每 300ms 监听租约、记忆纪元与权限变化；主动发言可接入可选 RSI 在线快评并支持输出「保持沉默」 |
| **Memory Extraction Worker（记忆与日程提炼）** | `internal/qqruntime/`（`extractLoop`）、`internal/store/memory_extraction.go` | 对话前同步提取 + 后台异步队列 | 调用 `memory_extract` 角色，在单次调用中同步输出：个人事实增改/遗忘/保密（`upsert`/`forget`/`set_visibility`）、对话约定提醒与微定时（`schedules`）、本人公历/农历纪念日（`anniversaries`）及语义回访（`proactive_followups`） | 严格受 ≥ 60 分双门槛约束；取消提醒与遗忘历史记忆对降分用户同样生效；凭据/隐私由代码兜底锁定 `private_only` |
| **Sticker Worker（表情采集与巡视）** | `internal/worker/sticker/`、`internal/scheduler/sticker_patrol.go` | 后台常驻采集 + 凌晨低频巡视 | 采集端做 `origin_asset_key` + `content_sha` 双重去重、内存下载与保留动图帧清洗、单次 `vision` 鉴图达标才落盘 PG/SeaweedFS；聊天端按标签/描述智能选图；巡视端在 `03:00–05:00` 用单次纯文本 `summary` 淘汰低质与同质重复 | 未绑定 `vision` 时绝不盲目下载落盘；30 天拒收指纹防复读刷鉴图；手工收藏豁免自动淘汰 |
| **Surf Worker（自主上网探索）** | `internal/worker/surf/`、`internal/scheduler/surf.go` | 后台自驱（每日随机槽位） | 支持面板热调兴趣模式（`mixed`/`custom_only`/`persona_auto`）、自定义兴趣与排除话题，结合北京时间年份/季度与避重标签生成搜索词；优先拉取已授 `pull_read` 的 HTTP 插件并按需经 Brave → OpenSERP 校验公网 IP 读取前 256 KiB 正文、公网配图与发布时间，入库见闻池并高门槛筛选头像候选 | 严禁读取任何用户聊天记录或 `private_only` 记忆；关闭开关时远程调用严格为 0；入库后即时唤醒见闻总结 |
| **Life Feed Summary Worker（见闻大脑总结）** | `internal/scheduler/life_feed.go`、`internal/model/life_feed.go` | 后台单并发（30s 轮询 + 即时唤醒） | 统一消化外部插件上报与自主上网采集的原始公开素材（外部插件免配 LLM Key），调用可选 `vision` + `summary` 结合激活人设打分（1–10）并生成摘要与第一人称感受 | 单并发 3 分钟租约、每小时总结配额与最多 3 次重试；高价值条目沉淀至 `bot_self` 公开记忆，高优 `trigger_event` 匹配公开记忆生成分享日程，不污染管理员全局知识库 |
| **Profile & QZone Worker（形象与 QQ 空间）** | `internal/worker/profile/`、`internal/scheduler/profile.go` | 后台双独立协程（10 分钟周期 + 手动唤醒） | 直连 NapCat 4.18.42 原生 Action：换头像（独立候选池 + `vision` 审美默认 ≥ 8）、改个签、自定义在线状态、改个人/空间资料、发说说（支持纯情绪短句与仅发表情包/图片的纯图动态）、拉取（含 `get_qzone_msg_list` 高分好友定点补拉）并延迟赞评 ≥ 60 分 QQ 好友动态，新鲜好友动态可触发主动私聊回访；Bot 自身空间动态与资料更新不写入聊天记忆层、不用于主动开场，仅在聊天中被用户主动问起时按需只读查询公开 `bot_profile_actions` 回应 | 资料与空间分协程、分锁、分模型槽、**双独立风控熔断器**（明确风控或连续失败 2 次立刻暂停并私聊告警管理员，绝不波及主聊天）；SQL 层彻底无 `private_only` 分支 |
| **Memory Compression & RSI Workers（夜间压缩与自进化）** | `internal/scheduler/memory.go`、`internal/store/memory_night.go`、`internal/store/rsi.go` | 北京时间 `03:00–05:00` 夜间 + 日间脏计数维护 | 夜间先执行 RSI 抽样评判（沉淀个体 `procedural` 习惯与去敏全局风格规则），再执行四维显著性筛选、余弦聚类、冷表归档、L3 画像刷新与可选 L2 RAPTOR/图谱构建；日间按脏计数执行轻量维护 | 按权限域（`scope_key`）细粒度隔离，不锁全局；RSI 与压缩均带每晚预算与独立超时，单步失败不阻断其余维护 |

---

## 二、四层记忆架构（L0–L3）设计

LunarVow 将长期记忆完全收口在单一 **PostgreSQL 17** 实例内（结合 `pgvector`、`pg_jieba`、`pg_textsearch`），在 4C4G 资源红线下实现分层存储、高精准混合召回与严格的 SQL 级隐私隔离。

### 2.1 四层存储映射

| 层级 | 职责与数据形态 | PostgreSQL 核心表 / 视图 |
| --- | --- | --- |
| **L0 · 原始与情景层** | 完整对话轨迹（热表与冷归档表统一视图）+ 跨期情景摘要（按话题与参与者打包，防长对话注意力稀释） | `conversation_messages` 视图（整合 `qq_messages` / `outbox` 与 `conversation_messages_cold` / `conversation_replies_cold`）、`memory_episodes` |
| **L1 · 摘要与原子层** | 去噪聚类话题摘要 + 原子长期记忆，支持 4 种结构化格式（`simple_note`、`enhanced_note`、`json_card`、`advanced_json_card`）与 3 类认知记忆（`semantic` 事实偏好、`episodic` 经历见闻、`procedural` 相处习惯） | `topic_summaries`、`user_memories`、`user_memory_cold`、`memory_fact_contents` 视图（`subject='bot_self'` 独立承载 Bot 自身公开见闻与形象记忆） |
| **L2 · 知识地图与网络层** | **RAPTOR 语义摘要树**（多层聚类递归摘要 + `pgvector` HNSW 索引）+ **轻量实体关系图谱**（关系边表 + SQL 递归 CTE 多跳查询），受面板运行期开关独立热控 | `raptor_summary_nodes`、`memory_graph_edges`、`memory_runtime_config` |
| **L3 · 开局导航层** | 轻量用户画像与专属称呼导航（称呼与边界 / 核心画像 / 近期与常聊 / 检索线索），开局直接注入 `system`；纯寒暄也可自然带入称呼并跳过远程向量调用 | `user_persona_nav` |

### 2.2 隐私与权限硬隔离

- **≥ 60 分双门槛**：仅经 NapCat 验证且当前好感度 ≥ 60 分的 QQ 好友才会沉淀与召回个人跨会话长期记忆（入库与读取/压缩时双重校验；低分对象直接跳过远程 Embedding / Reranker 调用）。
- **私聊分级与群聊 SQL 硬过滤**：私聊记忆按语义分为 `chat_shareable`（公开兴趣爱好，仅当该好友本人在群内发言或被显式提及/引用时可自然带入）与 `private_only`（隐私倾诉、手机号、身份证号、凭据，严禁进入任何群聊）。**群聊检索在 SQL 层强制过滤 `visibility_level = 'chat_shareable'`**，绝不仅依赖 Prompt 防泄密。
- **用户遗忘权与精确依赖失效（Scoped Epoch）**：每轮对话在 `memory_dependencies` 记录精确注入的记忆、情景与知识库切片修订号；好友随时可通过自然语言要求遗忘或收紧保密（降分至 0–59 仍保留撤回权），触发器仅按受影响 `scope_key` 清理关联向量、话题摘要、图谱边、RAPTOR 节点、L3 导航及关联提醒/生日，并递增局部 `memory_epoch`，绝不连坐中断无关用户或群聊的在途回复。

### 2.3 五阶段混合召回与 MMR 多样性重排

在线记忆召回遵循五阶段管道，并在管理台「记忆空间 → 召回沙盒」提供零副作用的逐阶段只读透视：

1. **前置准入过滤（SQL）**：按 `source_id`、会话类型、发言人好感度 ≥ 60、群聊 `chat_shareable` 与隐藏事件表划定唯一合法候选集合。
2. **BM25 词法召回**：优先使用 PostgreSQL `pg_jieba` + `pg_textsearch` 中文 BM25 索引；无扩展时自动回退至便携 Go 端中文双字切分 BM25。
3. **向量近邻检索**：通过远程 OpenAI 兼容 `/embeddings` 接口计算查询向量，在 `pgvector` 向量空间（按实际 URL + 模型自动隔离）检索语义近邻。
4. **RRF 倒排融合**：按倒排秩融合公式 `1 / (61 + rank)` 合并词法与向量候选（无向量配置或远程异常时平滑退化为纯 BM25，不阻塞聊天）。
5. **远程 Reranker 重排 + MMR 多样性选择**：调用兼容 Cohere 的 `/rerank` 精排后，执行 **MMR（Maximal Marginal Relevance）多样性去重**——综合固定初始相关性、90 天近因衰减与重要度权重，对近 3 轮已注入记忆施加 `×0.65` 疲劳衰减，并按词法重叠与向量余弦相似度扣除冗余惩罚（近重复直接剔除），避免每轮机械复读同一条记忆；最终按原子事实优先（携带北京时间与归属标注）、L2 树/图导航（关闭开关时远程调用严格为 0）与 L0 跨期情景的分层预算注入上下文。

### 2.4 上下文感知切分知识库（Contextual Retrieval）

管理员全局知识库（`memory_collections.scope='BOT_PUBLIC'`）采用 **Contextual Retrieval（上下文感知检索增强）** 范式，解决传统定长切分丢失主语与语境的问题，并与普通用户附件严格分流：

- **标题层级结构化切分**：支持 256 KiB UTF-8 TXT/Markdown，按 Markdown 标题层级与段落边界切分为目标 450 字符、上限 650 字符的语义切片，保留完整章节路径（`heading_path`），超长段落自动保留约 80 字符滑动重叠。
- **上下文语境补全（Contextual Enrichment）**：上传时可勾选启用 `summary` 模型上下文增强（最多 24 块、2 并发），将全文前 600 字概览（`doc_overview`）、当前章节路径（`section_path`）与切片正文一并输入，为每块生成 ≤ 60 字的专属语境背景说明（`context_summary`）拼入检索文本。
- **事务外批量向量与混合召回**：每批 16 块调用远程 Embedding；全部远程增强与向量计算均在数据库事务外完成（20 秒总预算），超时或失败自动降级保留本地切片与标题路径；在线聊天复用 BM25 + 查询向量 RRF 融合召回 Top 3 完整切片（约 1800 字符）。
- **用户附件分流**：普通用户发送的 TXT/Markdown 文件仅在当前 Turn 临时阅读，绝不自动导入全局知识库。

### 2.5 凌晨三层压缩与日间增量维护

- **四维显著性打分**：北京时间 `03:00–05:00` 按水位线对候选轨迹打分筛选低价值水话，公式综合四个维度：
  $$\text{Salience} = 0.24 \times \text{访问频次} + 0.18 \times \text{情绪/重要度} + 0.30 \times \text{时间近因(90天衰减)} + 0.28 \times \text{词汇独特性}$$
- **聚类摘要与冷热分离**：基于向量余弦相似度聚类生成 `topic_summaries`，并将旧原文与历史记忆载荷下沉至冷表（`conversation_messages_cold` / `user_memory_cold`）释放热表配额；缺少向量服务时仍可使用 `summary` 模型独立刷新 L3 导航。
- **日间增量维护**：通过 `memory_watermarks.dirty_count` 在白天轻量推进脏域更新，避免全量重算。

---

## 三、项目功能全景

### 1. 自然拟人化聊天体验
- **真实 QQ 气泡节奏**：支持将回复自然拆分为 1–3 条短气泡（500–1400ms 随机间隔，短句自动去句尾句号），支持文字与表情包分气泡发送或纯表情包回复。
- **动态运行状态与时间感知**：每轮自动注入北京时间（日期/星期/时段/工作日或周末）、近 10 分钟群活跃人数与条数、三档关系、今日轮次、会话间隔、私聊挂念及进行中联网任务；私聊历史间隔 ≥ 15 分钟或跨日自动插入时间锚点。
- **多模态与附件阅读**：支持好友私聊、群 `@` 及高分群旁听图片理解（经 `vision` 角色），无需额外模型即可基于协议元数据、GIF 与本地素材库区分表情包（含商城 `mface`/QQ 表情）与普通图片，表情包侧重情绪接梗/斗图、普通图片直接讨论重点内容；支持当轮阅读好友/群友发送的 UTF-8 TXT/Markdown 文本文件（单份 ≤ 256 KiB）。
- **多套热切换角色人设**：内置默认随和女生好友人设 **星奈（`sena-v3`）**，支持在面板创建、编辑、热切换多套人设（含核心人设、低/中/高三档关系语气、视觉表情审美与 RSI 评判锚点）。
- **提示词来源隔离**：采用稳定 `system` 前缀 + 真实 `user`/`assistant` 对话历史 + 末尾按来源与可信度（`source` / `trust`）分块标注的 XML 边界标签，对群背景、网页摘录、知识库与用户附件做无损标签转义，防御提示词注入。

### 2. 纯 Go 好感度引擎与社交边界
- **精确数值状态机**：新好友初始 5 分；新群聊按群内 ≥ 60 分好友占比动态计算初始分（5–60 分）；有效回复确认送达 +1 分（北京时间自然日上限 +5 分、30 秒冷却，群内好友与私聊共享积分池，非好友不加个人分）。
- **红线与负分隔离**：内置可配置 `RedlineChecker` 轻/重红线词库钩子（轻度在 ≥ 60 分记 0 分、低于 60 分 -1 分；重度一律 -10 分，群内非好友重度违规记个人负分优先拦截）；负分对象在 Go 代码层直接静默丢弃、零 LLM 调用，仅管理员可手动解封。
- **数据库级幂等**：所有加减分与调分同事务写入 `affinity_ledger` 唯一键账本，平台超时重推绝不重复计分。

### 3. 高分群双态旁听与统一主动社交
- **高分群双态旁听插话与群聊人物识别**：≥ 60 分群未 `@` 普通消息进入 50 条有界队列；被真实 `@`、引用回复 Bot 或巡检到期进入活跃参与窗口（60–100 分曲线、微防抖与打分门槛支持面板热调），窗口内通过纯 Go 多维打分（熟人加权、引用 Bot `+45`、延续同话题 `+25`、兴趣命中、同话题/引用已有有效回答 `-40`、他人互 `@ -35`、引用他人 `-35`、A–B–A 二人交替互聊 `-20`、近期发言密度软衰减）筛选后由模型自主决定接茬或保持沉默；结合群成员名片缓存（5 分钟 TTL，同名追加 `·QQ后4位`）自动还原 `@对象`、`[回复 姓名]` 与 Bot `[你回复 姓名]`，状态栏与 L3 画像标题显式锚定当前发言人，避免把群友间对话误判为对 Bot 发言。

#### 实时群聊话题分轨策略（主对话轨 × 群聊背景轨）

为避免群聊多话题并行串台、无关旁白污染主对话或把群友言行张冠李戴，系统按以下四段式策略处理实时群聊消息（详尽实现与公式见 [技术架构设计方案](docs/architecture.md)）：

| 分轨阶段 | 核心机制 | 关键边界与策略 |
| --- | --- | --- |
| **1. 入站四级静态归轨**<br>(`internal/store/topics.go`) | 持有 `threads` 行锁一次性写入 `qq_topic_members`（跨队列、异步联网与重启不变） | 优先级：**① 引用链 `reference`**（同群消息与 Bot `message_anchors`，支持穿冷表）→ **② 群内 `@` 群友 `mention`**（3 分钟内有轨发言）→ **③ 5 分钟 Top5 活跃话题打分**（`0.45*词元重叠 + 0.10*exp(-Δt/180s) + 0.45*exp(-Δt_own/120s) >= 0.40`，产出 `term_match` / `continuity`）→ **④ 新开话题 `start`** |
| **2. 回合领取防误并**<br>(`ClaimTurn`) | 防止并发发言在领取回合时被误合并成同一轮输入 | 相比私聊最多合并 12 seq，**群 `@` 回合仅允许合并连续 3 seq 内、同发言人、同非空 `topic_id`、`basis='supplement'` 且 `±2 秒` 内的补充消息**；`@` 超 180 秒 / 旁听超 120 秒自动过期清理 |
| **3. 双轨拆分与重排**<br>(`readChatHistory` / `groupAmbientRows`) | 将真实 `user`/`assistant` 主对话轨（`main`）与旁听背景轨（`group_ambient`）物理隔离 | **主轨（`main`）**：5 层引用拓扑（穿透 10 分钟窗口与冷表）+ 5 分钟 `@` 社交图 + 同人 120 秒连贯 + 同话题/同人；**直接 `@`/引用彻底剔除无关群友**，巡检旁听保留近 10 分钟多人群像；经 SQL Top 48 粗筛 → 社会关系还原 → Go 端 BM25 重排取最多 16 条 / 9000 字节。<br>**背景轨（`group_ambient`）**：未入主轨的近 10 分钟最多 8 条群消息（限 120 字）放入末尾 `<group_ambient>` 不可信边界，仅作氛围参考 |
| **4. 冷回溯与下游闭环** | 话题长跨度续接、巡检协同与诊断透视 | 命中引用或“上次/之前/后来/原话”等词触发 `summarizeTopic` 读取更早同话题最多 6 条摘要；后台按 `topic_id` 将 ≥ 8 条或静默 > 10 分钟的话题打包进 L0 `memory_episodes`；管理台「记忆空间 → 召回沙盒」逐条透视 `主对话轨` / `群聊背景`、`topic_id` 与 `拓扑链` |
- **主动私聊（`qq_dm_open`）**：优先跟进对话内语义回访及高分群好友被刷屏冷落时的溢出关切（`group_spillover`），否则按亲密度、静默时长、个人活跃时段与近 30 分钟高分群冒泡进行概率心跳；确认送达后首次未回冷却翻倍，连续 2 次未回自动挂起，好友再次私聊或管理员重置后恢复。
- **高分群主动开场与沉默复查（`qq_group_open`）**：高分群静默满设定时长且冷却到期后，携带近期群背景与新鲜公开见闻交由模型评估暖场或保持沉默；**无连续未回挂起**，按正常冷却持续评估，绝不污染群巡检水位。
- **对话内约定提醒与自主微定时**：自然对话中约定提醒（如“5 分钟后提醒我喝水”）由 `memory_extract` 顺手入库，到点精准唤醒；`reminder` 不占主动日上限、不计私聊疲劳、跳过主动挂起，**群聊到期自动组装真实 OneBot `@发起人`**，支持对话内语义取消。
- **内置公历/农历节日、生日与外部见闻分享**：内置 1900–2100 年纯 Go 公历/农历日历引擎（支持跨零点 00:00–00:30 节日问候）、自动扫描 ≥ 60 分好友本人公历/农历生日（严格仅发本人私聊），以及外部插件高优见闻（`trigger_event=true`）基于公开记忆匹配的主动分享。

### 4. 星奈见闻池与定时自主上网
- **云端大脑统一消化**：外部插件与云端自主上网采集的公开素材统一进入 `bot_life_feeds`，由云端复用已绑定 `summary`/`vision` 角色总结打分，高价值条目晋升至 `bot_self` 公开记忆，管理员也可一键精选固化至全局知识库。
- **安全抓取与零外调降级**：自主上网在 `DialContext` 层强校验解析后的公网 IP（拦截私网、回环、CGNAT 与云元数据地址）并限制 256 KiB 有界读取；关闭自主上网或对应子模块时远程调用严格为 0。
- **四项见闻条数热配置**：管理员可在面板自由调节——单次自主上网带回条数（1–10）、主动发言参考见闻条数（0–20）、形象与空间参考见闻条数（0–20）及每日外部见闻主动分享上限（0–50）。

### 5. 表情包公共池与低频纯文本巡视
- 自动候选经来源键 + 内容哈希双重去重、内存保留动图帧清洗、单次 Vision 鉴图打分达标后才落盘 PG 或 SeaweedFS 公共池；支持面板热调品味门槛、最大容量、每日/单消息入池上限；管理员上传或私聊引用收藏豁免自动淘汰；凌晨低频纯文本巡视自动清理低质与同质重复。
- 聊天选图支持多词分词与情绪同义词分层匹配、近期复用降权、35 秒常规冷却与斗图/纯图/索图免冷却，并同步支持主动开场与日程场景；历史中 Bot 发出的表情统一还原为 `[[sticker:标签]]` 标准协议，避免占位文本泄露。

### 6. 纯 NapCat 4.18.42 个人形象与 QQ 空间
- 无需 `onebot-qzone` 等第三方桥接，直连 NapCat 4.18.42 原生 Action 完成换头像（独立候选库上限/定期清理 + Vision 审美审核）、改个签、改在线状态、改个人/空间资料、发说说及逛 ≥ 60 分好友空间（全局流零命中时自动定点补拉高分好友 `get_qzone_msg_list`）随机延迟点赞/评论，近 24 小时新动态可复用主动私聊触发事件回访。
- 全部子开关默认关闭，支持面板热调频率/作息与 `direct`/`ai` 双模式即时测试；资料与空间配备**双独立风控熔断器**，遇风控立即暂停对应子模块并私聊告警管理员，绝不影响主聊天。

### 7. RSI 回复质量评判、B 站评论表达学习与情绪控制
- 默认关闭，开启并绑定 `critic` 后于每日凌晨抽样评判过观察期的已送达回复，将个体习惯沉淀为 `procedural` 记忆，并将多源共性问题经去敏归纳为最多 5 条 / 300 字全局风格规则（支持版本发布、回滚与可选在线主动快评）；同时支持从已巡航的 B 站视频高赞热评中学习鲜活吐槽表达写入 `bot_expression_patterns`。
- 内置动态情绪状态支持 **AI 每日自动更新（`ai_auto`）** 与 **管理员手动锁定（`manual`）** 两种模式，可在管理台「回复改进」页热切并支持手动触发即时 AI 情绪刷新。

### 8. 外部容器插件平台 v2.4、插件商店与纯标准库 Go SDK
- 独立容器/进程通过 `pull`（30 秒反向心跳，本地 NAT 免 FRP）或 `http` 双模接入，内置插件商店与可选伴生 `plugin-runner` 云端托管运行；使用单插件 Scoped Bearer Token，数据库严格分离插件声明 `capabilities` 与管理员实授 `granted_capabilities`（`pull_read` / `push_forward` / `life_feed` / `profile_write` / `chat_tool`）。
- 支持动态 Schema 表单（分组折叠、多选芯片组、排序与嵌套 `field_errors` 标红）、心跳上报 15 行脱敏日志、16 MiB 图文合并转发（按 3200 字符 / 9000 UTF-8 字节 / 14 节点 / 6 图自动分包且间隔 500ms，遇协议拒绝递归二分拆包至单节点才降级纯文本）；HTTP 插件支持主程序手动与每日最多 6 个北京时间定时自动拉取总结并合并转发；提供零第三方依赖的嵌套 Go 模块 [sdk/external](sdk/external/README.md) 供独立插件开发。

### B 站视频分享

QQ 好友私聊及已准入高分群的定时/主动开场见闻分享优先发送 B 站原生小程序卡片，并优先透传巡航封面或通过匿名 SPI Cookie（`buvid3`/`buvid4`，6 小时缓存 + 412 重试）拉取视频首页封面图（归一 HTTPS，失败回退默认图标）。若 NapCat 无法生成卡片或明确拒收，自动以链接回退。跨群聊、私聊与空间说说通过全局占位表避免同一视频反复刷屏转发。QQ 本人私聊分享要求是好感度 ≥60 的好友，从 B 站转到 QQ 或用后台测试还需已审核的账号绑定。普通聊天中的网址维持原样。

Compose 中的 Sera 使用 `sera_data` 持久化配置与登录态，WebUI 默认监听宿主机 `127.0.0.1:16100`。

当前数据库版本为 `00017`，已有部署请先执行迁移。详见[多平台网关](docs/multi-platform-gateway.md)和[卡片发送及排障](docs/multi-platform-gateway.md#bilibili)。

### 9. 18 页单二进制 Vue 3 管理面板与管理员命令
内置 Cookie/Basic Auth + CSRF 保护的 18 页分组管理台（`//go:embed all:dist`，支持 5 分组快捷搜索、统一浅/深色主题与移动端抽屉导航）：

| 分类 | 页面 |
| --- | --- |
| **运行诊断** | 运行概览、用量统计、后台任务、链路日志（中文脱敏 SSE 实时流）、操作审计 |
| **对话设定** | 模型配置（多 Provider / 9 角色热绑定 / 历史版本管理 / 模型与搜索源探测）、角色人设、回复改进（RSI） |
| **关系与记忆** | 群聊管理（双态曲线热调 / 静默 / 禁主动）、好友关系（好感度 / 主动私聊配置 / 疲劳重置）、记忆空间（L0–L3 检查 / 召回沙盒 / RAPTOR & Graph 热开关）、全局知识库 |
| **日常生活** | 星奈见闻、定时与日程、表情收藏、形象与空间 |
| **接入扩展** | 多平台网关、插件管理 |

---

## 四、技术栈

| 层级 | 核心选型与组件 | 说明 |
| --- | --- | --- |
| **后端与编排** | **Go 1.26**、[tRPC-Agent-Go](https://github.com/trpc-group/trpc-agent-go)、Gin、`coder/websocket`、`pgx/v5`、`goose/v3`、`log/slog` | `StateGraph` 编排入站路由与隔离检索 Worker，原生 Go + PostgreSQL 短事务维护状态机、记忆与调度，无隐式 AutoMigrate |
| **前端管理台** | **Vue 3**、TypeScript、Vite、Pinia、Vue Router、TDesign Vue Next、Lucide、ECharts、Vitest | 18 页单页管理控制台，经 `//go:embed all:dist` 编译内嵌至 Go 单二进制，运行期无需 Node |
| **数据库与检索** | **PostgreSQL 17**、`pgvector`、`pg_jieba`、`pg_textsearch` | 统一承载事件账本、好感度、L0–L3 记忆、中文 BM25、向量 HNSW、RAPTOR 树与图谱边表 |
| **对象存储与搜索** | **SeaweedFS 3.79**（可选）、Brave Search API、**OpenSERP `--raw`**（可选） | SeaweedFS 托管表情与插件图片（留空自动回退 PG）；搜索采用 Brave → OpenSERP 纯 HTTP 无浏览器降级链 |
| **QQ 协议层** | **NapCatQQ v4.18.42**（OneBot 11） | 反向 WebSocket `/onebot/v11/ws` 优先（兼容正向 WS），并直连原生个人形象与 QQ 空间 Action |
| **AI 模型策略** | 全远程 API Key 调用（OpenAI 兼容接口 + Cohere 兼容 `/rerank`） | 支持多 Provider 与 9 角色独立热绑定（`chat`/`router`/`summary`/`memory_extract`/`vision`/`critic`/`digest` + `embedding`/`reranker`）；内置 `internal/jsonobject` 宽容结构化输出解析（兼容思考链、Markdown 围栏与标量偏差），云端零本地模型推理进程 |
| **外部插件 SDK** | `lunarvow/sdk/external`（纯 Go 标准库） | 独立嵌套 Go 模块、零第三方依赖，内置 `pull`/`http` 双模 Runner、脱敏环形日志与强类型客户端 |
| **容器与交付** | Docker 多阶段构建（Node 22 → Go 1.26 → `scratch` 非 root 镜像）+ Docker Compose | 面向 4 核 4G 云服务器：Core Bot（≤ 512 MiB）+ PostgreSQL 17（≤ 1200 MiB）+ NapCat（≤ 1 GiB）+ 可选 SeaweedFS（256 MiB）+ 可选 OpenSERP（128 MiB） |

---

## 五、快速启动（Docker Compose）

```bash
# 1. 复制配置模板并填写数据库密码、管理后台密码、QQ 账号与 OneBot Token（切勿提交 .env）
cp .env.example .env

# 2. 构建 bot（自动构建并内嵌 Vue 3 管理面板）与 PostgreSQL 17 扩展镜像
docker compose build bot postgres

# 3. 启动数据库并执行显式数据库迁移
docker compose up -d --wait postgres
docker compose run --rm bot check-config
docker compose run --rm bot migrate up
docker compose run --rm bot migrate status

# 4. 启动全部服务（bot / postgres / napcat / seaweedfs / openserp）
docker compose up -d
```

启动完成后：
1. 访问 `http://127.0.0.1:18080/` 登录管理面板，在「模型配置」中绑定远程服务商与各角色模型。
2. 访问 `http://127.0.0.1:16099/webui` 登录 NapCatQQ，配置反向 WebSocket 客户端指向 `ws://bot:8080/onebot/v11/ws` 并填入与 `.env` 中 `LUNARVOW_QQ_TOKEN` 一致的 Token。

> 更多可选环境变量（搜索源、记忆开关、RSI、SeaweedFS、聊天采样参数与 NapCat 固定设备指纹等）请参阅 [.env.example](.env.example)。

---

## 六、管理员私聊命令速查

仅非匿名管理员本人私聊（配置 `LUNARVOW_QQ_ADMIN_ID`）生效，支持中英文参数混用；普通用户或群聊中的同类文本仅作普通聊天处理：

| 中文命令 | 英文兼容写法 |
| --- | --- |
| `/帮助`、`/管理 帮助` | `/help`、`/bot help` |
| `/管理 状态` | `/bot status` |
| `/管理 停止 [私聊\|群 ID]` | `/bot stop [dm\|group ID]` |
| `/管理 好友 QQ号 [分数\|刷屏\|辱骂\|恢复\|禁图\|开图\|禁主动\|开主动]` | `/bot relation ...` |
| `/管理 群 群号 [分数\|恢复\|静默\|解除静默\|禁主动\|开主动]` | `/bot group ...` |
| `/管理 待办 添加 内容`、`列表`、`完成 编号` | `/bot todo add\|list\|done ...` |
| `/管理 兴趣 添加 兴趣名`、`列表`、`删除 兴趣名` | `/bot interest add\|list\|remove ...` |
| `/管理 触发 记忆\|群巡检\|群开场\|主动私聊\|评判\|表情巡视 [目标ID]` | `/bot trigger memory\|group\|group_open\|dm\|rsi\|sticker_patrol [ID]` |

引用图片后发送 `收藏表情：标签1 标签2 | 可选描述` 可手工收录表情至公共池。

---

## 七、仓库目录结构与文档导航

### 目录结构

| 目录 | 职责说明 |
| --- | --- |
| `cmd/bot/` | 程序入口（`serve` / `migrate` / `check-config` / `healthcheck` / `qq-inspect`）与优雅停机 |
| `internal/config/`、`internal/trace/` | 配置与环境变量校验、中文北京时间脱敏日志与 SSE 环形缓冲 |
| `internal/napcat/`、`internal/qq/`、`internal/qqruntime/` | OneBot 11 客户端与原生形象/空间封装、消息规范化、实时收发循环与协程编排 |
| `internal/router/`、`internal/workflow/`、`internal/model/`、`internal/prompt/` | tRPC-Agent-Go 入站路由与状态图、9 角色模型网关与统一提示词边界隔离 |
| `internal/affinity/`、`internal/redline/`、`internal/calendar/` | 纯 Go 好感度状态机、红线词库钩子与 1900–2100 年公历/农历日历引擎 |
| `internal/worker/` | 上下文隔离的执行单元：`chat/`、`digest/`、`search/`、`sticker/`、`surf/`、`profile/` |
| `internal/memory/`、`internal/rsi/`、`internal/storage/`、`internal/store/` | 四层记忆与压缩检索、RSI 回复评判、PG/SeaweedFS 对象存储与 PostgreSQL 持久层 |
| `internal/scheduler/`、`internal/transport/`、`internal/pluginhost/` | 后台自驱调度器、HTTP API/探针/反连端点与内外置插件宿主 |
| `sdk/`、`sdk/external/` | 内置编译期插件接口与零依赖纯标准库外部 Go 插件 SDK |
| `web/`、`web/admin/` | Vue 3 管理面板源码与 `//go:embed all:dist` 静态资源嵌入包 |
| `migrations/`、`deployment/` | `goose` 显式 SQL 迁移（当前版本 15，`00001_init.sql`–`00015_video_feed_refs.sql`）与 PostgreSQL 17 扩展镜像构建文件 |

### 文档导航

- [技术架构设计方案](docs/architecture.md) — SuperAgent 双驱动引擎、好感度与社交规则、四层记忆隔离、统一自驱唤醒、见闻池与外部插件协同架构
- [管理面板与运维入口](docs/admin-console.md) — 18 个管理页面、认证与 CSRF、HTTP API 接口及管理员私聊 `/管理` 命令完整参考
- [外部插件协议 v2.4 与纯 Go SDK 规范](docs/plugin-protocol.md) — `pull`/`http` 协议、插件商店与伴生 Runner、Scoped Token 权限、动态 Schema、主程序定时拉取转发与见闻上报接口
- [Go 外部插件 SDK](sdk/external/README.md) — 零第三方依赖嵌套模块 `lunarvow/sdk/external` 使用指南
- [RSI 回复质量与相处习惯](docs/rsi.md) — 夜间评判、个体习惯沉淀、全局风格归纳与在线主动快评机制
- [分阶段实施计划](docs/implementation-plan.md) — 项目阶段总览、目录职责与验证底线

---

## 使用声明与开源协议

本项目仅供个人学习研究与私域好友日常互动使用，请遵守相关平台服务规范与当地法律法规；因高频或不当操作导致的账号限制由使用者自行承担。

本项目基于 [MIT License](LICENSE) 开源。
