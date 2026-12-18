# AGENTS.md — LunarVow 拟人化 QQ 机器人（Go + tRPC-Agent-Go + PostgreSQL）开发规范

本文件为所有参与本仓库开发的 AI 编程助手与工程师提供强制性架构约束、代码边界、反过度防御准则与验收标准。**设计方案、修改代码、编写迁移或执行 Code Review 前，必须完整遵守本规范。**

---

## 1. 项目定位与绝对禁止项（Hard Non-Goals）

本项目是一个**高度拟人化的个人 QQ 数字好友机器人**（详见 `docs/architecture.md` 与 `docs/implementation-plan.md`），核心目标是像真人好友一样聊天、记忆、按好感度互动并拥有自己的生活节奏，而非多租户金融账本或通用宿主机执行 Agent。

* **禁止泛化为通用 AI Agent**：不得为普通用户添加执行宿主机命令、修改本地代码/文件、万能工具链等能力。所有工具调用仅服务于“像真人一样社交与生活”（如临时联网查资料、挑选表情包、后续按人设刷视频）。
* **锁定技术栈**：
  * 语言与编排：Go + [tRPC-Agent-Go](https://github.com/trpc-group/trpc-agent-go)（OpenAI 兼容模型适配与 `StateGraph` 状态图编排）
  * 数据库：PostgreSQL 17（含 `pgvector`、中文分词 [pg_jieba](https://github.com/jaiminpan/pg_jieba) 与 BM25 扩展 [Timescale pg_textsearch](https://www.tigerdata.com/blog/introducing-pg_textsearch-true-bm25-ranking-hybrid-retrieval-postgres)）
  * QQ 接入：[NapCatQQ](https://github.com/NapNeko/NapCatQQ)（OneBot 11 反向 WebSocket `/onebot/v11/ws` 优先，兼容正向 WebSocket）
* **4 核 4G 云端资源红线**：
  * **所有 AI 模型（主对话 LLM、路由/总结/记忆提炼轻量 LLM、视觉打标模型、Embedding、Reranker）一律通过远程 API Key 调用**。禁止在云端 Go 服务中引入本地模型权重、Python 推理进程或无头浏览器。
  * **轻量网页搜索必须部署在云端 Go 服务内**（调用搜索 API 如 Brave Search 或轻量 HTTP 抽取），供普通对话随时联网查询，不依赖本地电脑。

---

## 2. 仓库目录结构与模块边界

新增或重构代码必须落入对应职责模块，禁止绕过准入检查或散落隐式状态：

| 目录 | 职责边界 |
| --- | --- |
| `cmd/bot/` | 程序入口（`serve` / `migrate` / `check-config` / `healthcheck` / `qq-inspect`）、依赖组装与优雅停机 |
| `internal/config/` | JSON 配置与 `LUNARVOW_*` 环境变量校验、密钥文件/环境变量读取（严禁在日志打印或提交 `.env` 真实密钥） |
| `internal/napcat/`、`internal/qq/` | OneBot 11 正/反向 WebSocket 会话管理、心跳重连、好友列表与群成员缓存、消息规范化与出站协议封装 |
| `internal/router/`、`internal/workflow/` | 基于 `tRPC-Agent-Go` 状态图的入站事件分流与工作流执行封装 |
| `internal/qqruntime/` | QQ 实时收发循环、路由/检索任务协调与后台维护协程生命周期管理 |
| `internal/affinity/`、`internal/redline/` | 纯 Go 好感度增减计算规则与 `RedlineChecker` 词库钩子（默认词库留空，通过配置注入） |
| `internal/worker/` | 上下文强隔离的执行单元：`chat/`（聊天生成）、`digest/`（64 容量 FIFO 内容解析防积压队列，服务每日简报/见闻总结/多平台视频与帖子摘要）、`search/`（云端公开网页检索）、`sticker/`（表情来源解析、双重去重与选图）、`surf/`（自主上网）以及 `profile/`（纯 NapCat 形象与空间） |
| `internal/gateway/` | 多平台聚合网关（阶段五新增）：外层协议驱动（`bilicat.v1` 直连独立 B 站无头客户端 Sera + 通用 `channel.v1` 面向抖音/贴吧等动态发现接入）与内层统一聚合中枢，QQ 保留原生底座不经此网关 |
| `internal/memory/` | 记忆文本归一化、四种笔记/卡片建模、`retriever/`（BM25/余弦/RRF 融合与远程 Embedding/Reranker 客户端）、`compression/`（四维显著性筛选、余弦聚类、RAPTOR 树与图谱抽取） |
| `internal/store/` | PostgreSQL 统一持久层与短事务账本（会话 `Thread`/`Topic`、好感度流水、群有界队列、L0–L3 记忆与 `memory_episodes` 读写与夜间冷归档、表情素材库、外部插件平台与状态） |
| `internal/scheduler/`、`internal/calendar/` | 后台定时自驱调度器（按类型并行消费管理触发队列、高分群到期巡检、主动私聊、凌晨 `03:00–05:00` RSI/记忆压缩/表情巡视；以及后续高分群主动开场与沉默复查、对话内日程唤醒、内置公历/农历节日与生日扫描、自主微定时与外部事件触发、自主上网与形象维护） |
| `internal/transport/`、`web/` | HTTP 探针、反向 WS 端点、Cookie/Basic+CSRF 18 页管理后台、通用转发推送与 `/api/plugins/v1` 外部插件平台接口（`web/dist` 使用 `//go:embed all:dist` 内嵌） |
| `internal/pluginhost/`、`sdk/` | 编译期受控内置插件宿主、外部容器插件平台 v2.4（`pull`/`http` + Scoped Token + 动态 Schema）与纯标准库插件契约（含 `sdk/external/` 独立纯标准库 Go 外部插件 SDK） |
| `migrations/`、`deployment/` | `goose` 显式版本迁移 SQL（当前版本 `00001` ～ `00015`，下一版 `00016`，禁止业务启动时隐式 `AutoMigrate`）及 PostgreSQL 扩展镜像构建文件 |

---

## 3. 核心架构不变量（Architecture Invariants）

### 3.1 双驱动引擎与上下文强隔离（严禁引入冗余“总控主 Router”）
* **实时事件引擎**：仅由 `QQ 对话 Router` 承接 QQ 入站消息；普通闲聊经代码准入后直接走 `Thread` 直通路径（零多余路由 Token 消耗）。当对话涉及实时公开事实时，拉起轻量网页搜索 Worker，**搜索完成后仅将精简摘录与来源链接交回原聊天 Turn（结合原问题、当前 Topic 与已授权记忆统一生成回复）**，禁止脱离原对话上下文孤立作答，也禁止把原始杂乱网页正文灌入主上下文。
* **后台定时自驱引擎**：群队列巡检、主动私聊、高分群主动开场与沉默复查、对话内自主日程、内置节日/生日/定时器、外部插件事件唤醒、凌晨记忆压缩、自主上网探索与形象/空间维护均由 `internal/scheduler` 按各自时间窗/到期时间直接触发，**不得经过任何 LLM 主 Router 分发**。

### 3.2 严格互斥的入站消息路由优先级
消息经幂等去重（`qq_ingress_keys`）、负分封禁与 `RedlineChecker` 检查后，**必须按以下顺序互斥分流**，严禁同一条消息既触发即时回复又被巡检二次回复：

1. **私聊消息 & 群聊真实 `@机器人`**：走 `Thread` 直通即时回复通道（同一 `Thread` 串行防抢话，基于引用与时间窗关联 `Topic`）。已进入直通通道的消息保留在对话轨迹中作为背景，但**绝不再入群巡检队列**。
2. **低分群（好感度 < 60）未 `@` 的普通消息**：保持安静，不进入主动回复队列、不调用 LLM。
3. **高分群（好感度 ≥ 60）未 `@` 的普通消息**：**只进入该群的固定容量有界队列**（容量上限 50 条，超出淘汰最旧普通消息正文并保留去重键），绝不走即时直通。高分群采用 **「巡检等待间隔（`next_check_at`）↔ 活跃参与回复窗口（`active_until`）」双态节奏**（60～100 分时间曲线参数、微防抖秒数与打分门槛支持在 Web 管理后台动态自由调节，无需重启）：被真实 `@` 或巡检间隔到期后进入活跃参与窗口，窗口内基于游标水位（`checked_through`）对新增未处理消息执行**微防抖聚批 + 纯 Go 多维参与度打分（含熟人倾斜、引用接话加权、近期发言密度动态软衰减，严禁设单次窗口固定回复条数硬上限）+ 机器人自主决定是否接话**，回复窗口到期后转入下一轮巡检间隔。

---

## 4. 好感度引擎、角色权限边界、幂等性与社交规则

* **普通用户零控制开关权限**：对除管理员以外的一切好友与群成员，机器人纯粹是真人感 QQ 好友——**普通用户无权修改任何机器人功能开关**（如配图开关 `media_optout`、主动私聊开关 `proactive_optout`、群静默 `muted_until`、中止回复等），此类开关一律仅限管理员通过 Web 管理后台或管理员私聊 `/bot` 命令控制（用户仅保留第 5 节规定的本人历史记忆遗忘/收紧可见性口头权利）。
* **类型化状态一律由纯 Go 代码与 PostgreSQL 事务维护**：好感度分值、每日加分额度、冷却时间、群双态窗口与巡检水位严禁交由 LLM 估算。
* **精确数值规则**：
  * **初始分**：新好友固定为 **5 分**；新群聊按 `5 + floor(55 × 群内好感度 ≥ 60 的好友数 / 除 Bot 外群成员数)` 动态计算（范围 5–60 分；名单暂不可用时先取 5 分并在首次拿到有效名单时补算一次，人工设分后停止补算）。
  * **正向加分**：有效聊天回复确认送达后 **+1 分**，北京时间自然日上限 **+5 分**，30 秒防刷冷却（按消息入库时间结算）。群聊中仅当发言者经 NapCat 好友缓存确认为 **QQ 好友**时同步累加个人好感度（与私聊共用积分池与日上限；非好友不加个人好感分）。管理员作为 QQ 好友同样正常累积好感度并适用 60 分门槛。
  * **负向扣分**：轻度命中在 ≥ 60 分好友或群聊中 **记 0 分（不扣分）**，低于 60 分 **-1 分**；重度违规无论分数多高一律 **-10 分**（群内非好友重度违规同步记入个人负分流水，个人跌入负分后优先拦截该发言人，防止单人恶意刷词反复连累群扣分）。
  * **负分隔离（< 0 分）**：Go 代码层直接拦截丢弃，**零大模型调用**；仅限管理员通过私聊 `/bot` 命令或 Web 管理后台手动解封，禁止自动回暖。
  * **熟人倾斜与主动社交**：高分群参与度打分对 ≥ 60 分好友发言及引用接话赋予更高正权重，问题已有明确回答或他人点对点互 `@` 时降权抑制，交由对话模型自主决定接茬或保持沉默；≥ 60 分好友在开启 `LUNARVOW_QQ_PROACTIVE_DM` 且面板 `proactive_dm_config.enabled` 时，由调度器优先处理到期语义回访，否则进行概率心跳。默认北京时间 09–23 点、最短静默 12 小时、60/80/90 分冷却 48/24/12 小时及 2–15 分钟随机延迟，均可在面板热调并支持跨零点；结合近半小时高分群冒泡和个人小时分布加权，模型仍可保持沉默。确认送达后首次未回冷却翻倍，连续两次未回自动挂起，好友再次私聊或管理员重置可恢复；管理员手动测试跳过作息、个人冷却和概率，仍保留两分钟全局间隔、每日上限及好感度/禁主动/挂起边界，并回报实际是否发起评估。后续高分群主动开场与沉默复查（`qq_group_open`）对齐主动私聊条件，但**明确取消“连续两次未回自动挂起”限制，完全按正常冷却周期照常再评估**；对话内自主日程唤醒（群聊到期自动 `@发起人`）、Bot 自主公历/农历节日与记忆生日扫描及外部事件唤醒同时支持用户私聊与高分群聊。
* **数据库级幂等硬要求**：
  * 所有加减分、群补分与管理员调分必须同事务写入 `affinity_ledger`（唯一键 `(platform_msg_id, target_type, target_id, change_reason)`，`INSERT ... ON CONFLICT DO NOTHING`），确保超时重推绝不重复计分。

---

## 5. 记忆层（L0–L3）、隐私隔离与配置开关

* **四层存储映射**：
  * `L0`：`conversation_messages` 视图（整合热表 `qq_messages`/`outbox` 与冷归档表 `conversation_messages_cold`/`conversation_replies_cold`）+ `memory_episodes`（L0 跨期情景摘要）。
  * `L1`：`topic_summaries`（去噪聚类摘要）+ `user_memories` 及冷表 `user_memory_cold` / 视图 `memory_fact_contents`（支持 `simple_note`、`enhanced_note`、`json_card`、`advanced_json_card` 四种格式与 `procedural`、`episodic`、`semantic` 三类记忆；后续 Bot 自主上网、插件见闻与形象变更沉淀到独立主体 `subject='bot_self'`、`visibility='BOT_PUBLIC'`、`visibility_level='chat_shareable'`、`thread_id=NULL`、`admin_curated=false`，不自动写入管理员 `memory_collections.scope='BOT_PUBLIC'` 知识库）。
  * `L2`：`raptor_summary_nodes`（RAPTOR 树节点，支持 `pgvector` 与 HNSW 索引）+ `memory_graph_edges`（PG 轻量关系边表，递归 CTE 多跳查询）。
  * `L3`：`user_persona_nav`（在 `PrepareContext` 开局直接注入画像与专属称呼；纯寒暄同样可用开局导航与称呼，但跳过远程 Embedding / Reranker 调用）。
* **准入门禁与群聊隐私硬隔离**：
  * **仅好感度 ≥ 60 分的用户**（入库时与读取/压缩时双重校验）才沉淀和使用跨会话长期记忆；低于 60 分跳过远程向量与重排调用。
  * 私聊记忆区分 `chat_shareable`（公开兴趣爱好，仅在该好友本人于群内发言时可自然带入）与 `private_only`（隐私/倾诉，严禁进入任何群聊），支持用户口头按名称或内容撤回/开启群共享。
  * **群聊检索与查看记忆必须在 SQL 层强制过滤 `visibility_level = 'chat_shareable'`**，禁止仅靠 Prompt 防泄密。
* **管理员全局知识库与用户文件分流**：`memory_collections.scope='BOT_PUBLIC'` 文档仅通过管理员后台上传，支持 256 KiB TXT/Markdown，按标题层级/段落切成目标 450、上限 650 字符的 `memory_artifact_chunks`，长段保留约 80 字符重叠。可选 summary 背景增强最多 24 块、两并发，Embedding 每批 16 块；所有远程处理在入库事务外，失败保留本地切片。聊天仅检索允许外发的 BOT_PUBLIC 切片，BM25/关键词与已有查询向量 RRF 融合，最多 3 块、总计约 1800 字符，不再截取文档前 250 字节。普通用户文件只在当前 Turn 阅读，有价值个人事实仍按 ≥60 分双门槛提炼 L1，严禁自动导入全局知识库。
* **语义回访边界**：`memory_extract` 在原调用中可附带 followup；纯 Go 持久化到期时间、随机延迟、48 小时主题去重与过期状态。群聊转私聊仅针对 ≥60 分群内 ≥60 分好友明显情绪/求助且被后续多人刷屏冷落的情形，禁止把普通群发言或上线信号当作盯梢由头。群冒泡仅影响心跳概率，绝不触发额外主 Router。回访摘要不得保留明文凭据，遗忘关联内容时取消对应回访。
* **凌晨压缩与结构化索引开关（先完整实现、可配置启停）**：
  * 每日北京时间 `03:00–05:00` 按水位线增量执行：四维显著性打分淘汰 → 余弦聚类生成摘要并将原文/卡片下沉冷表释放热配额 → 刷新 L3 导航及可选 L2 索引。
  * RAPTOR 与 Graph 同时受 `memory.structured_index.raptor_enabled` / `graph_enabled`（或环境变量 `LUNARVOW_MEMORY_RAPTOR_ENABLED` / `LUNARVOW_MEMORY_GRAPH_ENABLED`）独立控制；关闭时构建与在线检索的树/图谱远程 API 调用必须严格为 0，并平滑回退至混合检索。

---

## 6. 多平台聚合网关、外部 Go 插件与风控熔断

* **QQ 原生底座 + 多平台聚合网关（详见 `docs/multi-platform-gateway.md`）**：QQ（`qq_onebot11`）始终保持原生底座直连 NapCat，不经聚合网关；B 站（独立仓库 `Sera` / BiliCat，`bilicat.v1`）、抖音、百度贴吧等外部社媒平台均通过独立无头客户端（零 LLM、零记忆、反向 WS 免 FRP）接入 `internal/gateway/`。接入鉴权严格分离客户端声明 `advertised_capabilities` 与管理员实授 `granted_capabilities`；各平台在 `sources` 独立隔离并带命名空间前缀（`bilibili_im:`/`douyin_im:`/`tieba_im:`），出站严格走 `outbox → actions → sources` 确定性回发，私信进 LLM 仅允许同源 L0 与 `bot_self` 公开记忆（严禁跨源泄露 QQ `private_only` 隐私，且不触发 QQ 群巡检/表情/空间/RSI 采样）；各平台独立配置的刷视频/刷帖子频率由 `internal/scheduler` 纯 Go 定时触发（绝不经 LLM 主 Router），公开素材入 `bot_life_feeds` 走 `digest` 队列晋升 `bot_self`，客户端离线或熔断自然跳过零积压。
* **外部插件协议与本地可选服务（免 FRP、插件零模型 Key、离线即跳过）**：通用外部业务插件（如简报生产器、定向采集等）一律通过独立仓库/进程按外部插件协议 v2.4（`pull` / `http` + Scoped Bearer Token）接入，统一基于纯标准库 Go SDK `sdk/external/` 开发。本地电脑 NAT 环境直接使用 `pull` 模式 30 秒反向心跳接入，无需部署 FRP 内网穿透，离线自然跳过零积压；插件仅采集原始素材上报 `life_feed` 或调用 `llm_digest`（走 `digest` 队列），由云端大脑复用面板已配模型总结，避免在插件重复配置 LLM API Key。鉴权时严格分离插件声明 `capabilities` 与管理员实授 `granted_capabilities`（`/register` 不可自提权）。
* **纯 NapCat 4.18.42 个人形象与 QQ 空间熔断**：换头像（`set_qq_avatar`）、改个签（`set_self_longnick`）、自定义在线状态（`set_diy_online_status`）、发 QQ 空间说说（`send_qzone_msg`）及逛 ≥60 分好友空间（`get_qzone_feeds` / `like_qzone` / `comment_qzone`）全部直连 NapCat 4.18.42 原生扩展 Action，**不引入 `onebot-qzone` 第三方桥接**。资料/头像与 QQ 空间设严格频率上限与**双独立风控熔断器**，遇风控错误立即停用对应子模块并私聊通知管理员，绝不波及主聊天链路；发说说与空间评论严禁泄露任何 `private_only` 隐私记忆。

---

## 7. 反过度防御铁律（Mandatory `anti-overdefense` Skill）

在设计功能、编写代码/迁移以及执行自我审查（Self-Review / Code Review）前，**必须读取并严格执行** `.agents/skills/anti-overdefense/SKILL.md`：

1. **区分真实安全边界与“合规剧场”**：严守第 3–5 节列出的文档硬边界，但**坚决否决文档未要求的过度防御**。
2. **严禁以下反拟人化/过度保守模式**：
   * 禁止在已有功能开关外擅自叠加二次确认列（如已有收集开关又另造默认关闭的子开关）、免责勾选框或强制逐条人工审批；
   * 禁止用脆弱的字面连续子串校验、固定前缀暗号或包含日常高频多义词（如“救命”“病”“密码”“不要上传”）的一刀切正则黑名单替代语义判断；
   * 禁止使用全库单点纪元锁让单用户的记忆/配置修改连坐中断其他无关用户或群聊正在生成的回复；
   * 禁止使用破坏性清洗（如把 GIF 动图重编码为静态单帧 PNG、把群友昵称哈希成不可读代号、用极端 CSP 封死管理后台自身预览）或强制在日常聊天回复尾部硬拼裸 URL；
   * 禁止假定所有上游模型/向量网关均为无参公网 `https://` 而阻断容器内网 `http://` 代理或合法 Query 参数；
   * 在自审阶段，**将“损害正常聊天体验的过度防御”视为必须移除的缺陷**，禁止每轮 Review 层层加码新限制。

---

## 8. Go 工程规范与提交前必检清单

1. **事务严禁包外部 IO**：PostgreSQL 事务仅做短状态读写与落账；**严禁在数据库事务内调用任何远程 LLM / Embedding / Reranker / Search API、下载外部媒体或发送 WebSocket 请求**。
2. **超时、日志与密钥安全**：所有外部 HTTP / API / DB 调用必须透传带明确超时的 `context.Context`；日志统一使用 `log/slog`，严禁读取、打印或提交 `.env` 中的真实密钥、Token 或 `private_only` 隐私原文（配置项变更同步更新 `.env.example` 与 `CHANGELOG.md`）。
3. **修改代码后的必跑验证命令**：
   * 全仓单元测试与竞态检查：`go test -mod=vendor -race -count=1 ./...`
   * 静态检查（含集成测试构建标签）：`go vet -mod=vendor -tags=integration ./...`
   * PostgreSQL 集成回归（数据库可用时）：`go test -mod=vendor -race -tags=integration -count=1 ./internal/qqruntime`
   * 核心回归红线：85 分群未 `@` 消息仅入队不直通且 `@` 已回消息不二次巡检；同一消息重推 3 次好感度仅结算 1 次且非好友不加个人分；群聊绝不召回 `private_only` 记忆；`raptor_enabled=false` / `graph_enabled=false` 时对应远程调用严格为 0。
