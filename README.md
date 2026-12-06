# LunarVow

LunarVow 是一个面向 QQ 好友私聊与群聊的**高度拟人化个人数字好友机器人**，基于 **Go + [tRPC-Agent-Go](https://github.com/trpc-group/trpc-agent-go) + PostgreSQL 17 + Vue 3 单二进制管理面板** 构建，专为 **4 核 4G 云服务器** 低资源常驻场景设计。

LunarVow 是专注于像真人好友一样聊天、建立关系、拥有长期记忆、生活节奏、个人见闻与 QQ 空间日常。

---

## 核心特性

- **轻量级 SuperAgent 内核与双驱动架构**：
  - 借鉴 SuperAgent 的 **Router–Worker 分离、上下文强隔离与权威状态账本** 理念，基于 `tRPC-Agent-Go` `StateGraph` 与 PostgreSQL 构建 `Thread` / `Topic` / `Turn` / `Ticket` / `Mandate` / `Transactional Outbox` 状态机，全链路支持租约围栏、幂等防重与单调回执，所有外部 IO 均在数据库事务外执行。
  - 针对个人 QQ 场景取消冗余“总控 LLM Router”，采用 **实时事件引擎 + 后台定时自驱引擎** 双驱动，普通闲聊直通零多余路由 Token。
- **自然拟人化对话体验**：支持 1–3 条自然短气泡拆分、独立或纯表情包回复、图文理解、当轮只读 TXT/Markdown 附件阅读，以及经由隔离 `Ticket` 异步执行的云端网页搜索（Brave Search → OpenSERP `--raw` 自动降级）。
- **纯 Go 好感度与社交节奏引擎**：
  - 精确维护好友与群聊好感度及数据库幂等账本；负分对象在代码层直接静默隔离，仅管理员可手动解封。
  - **高分群（≥ 60 分）双态旁听参与**：50 条有界队列 + 「巡检等待 ↔ 活跃参与窗口」双态节奏、多维参与度打分与模型自主接话/沉默决策。
- **统一主动社交与自驱生活**：
  - **主动私聊**：优先跟进对话内语义回访与群聊冷落关切，否则按亲密度、群冒泡与个人活跃时段进行概率心跳，带未回退避与连续两次未回自动挂起。
  - **高分群主动开场与沉默复查**：按作息窗、静默时长与冷却评估暖场开聊（结合公开见闻，无连续未回挂起）。
  - **统一日程、节日与定时唤醒**：自动识别对话中的提醒约定（群聊到期自动 `@发起人`）、内置 1900–2100 年公历/农历节日与本人记忆生日扫描、自主微定时及高优外部见闻分享。
  - **自主上网与星奈见闻池**：白天低频自主搜索公开兴趣并交由云端大脑总结，沉淀至 `bot_self` 公开记忆；支持管理员热调单次上网条数、聊天/形象引用条数与每日外部见闻分享上限。
- **四层长期记忆（L0–L3）与严格隐私隔离**：
  - 基于 PostgreSQL 17（`pgvector` + `pg_jieba` + `pg_textsearch`）实现热/冷轨迹与跨期情景（L0）、原子笔记/卡片（L1）、可选 RAPTOR 摘要树与实体关系图谱（L2）及开局画像导航（L3）。
  - 仅 ≥ 60 分好友沉淀与使用跨会话长期记忆；群聊检索在 SQL 层强制过滤 `visibility_level = 'chat_shareable'`，严禁泄露 `private_only` 隐私；支持用户口头遗忘与收紧共享。
  - 内置管理员全局知识库（Markdown/TXT 结构切分、可选摘要增强与混合检索）与北京时间 `03:00–05:00` 凌晨压缩维护。
- **纯 NapCat 4.18.42 个人形象与 QQ 空间**：直连 NapCat 原生 Action 实现换头像（Vision 审美审核）、改个签、自定义在线状态、发说说与逛 ≥ 60 分好友空间点赞/评论，配备资料与空间双独立风控熔断器，无需 `onebot-qzone` 等第三方桥接。
- **公共表情池与 RSI 回复质量进化**：内存先审后存、双重去重、PG / SeaweedFS 双后端与凌晨纯文本低频巡视；可选 RSI 夜间评判沉淀个体相处习惯与去敏全局风格规则。
- **外部容器插件平台 v2.1 与纯标准库 Go SDK**：支持 `pull`（30 秒反向心跳，本地 NAT 免 FRP）与 `http` 双模接入、细粒度 Scoped Bearer Token（`push_forward` / `life_feed` / `profile_write`）、动态配置表单与心跳日志上报；外部插件无需配置模型 API Key，由云端统一总结见闻。
- **17 页单二进制 Vue 3 管理面板**：`//go:embed all:dist` 内嵌，支持 Cookie/Basic Auth + CSRF 保护、多套热切换角色人设（内置星奈 `sena-v3`）、多 Provider 与 8 角色模型热绑定/探测、只读分层召回沙盒与实时中文 SSE 链路日志。

---

## 技术栈

| 层级 | 核心选型与组件 | 说明 |
| --- | --- | --- |
| **后端与编排** | **Go 1.26**、[tRPC-Agent-Go](https://github.com/trpc-group/trpc-agent-go)、Gin、`coder/websocket`、`pgx/v5`、`goose/v3`、`log/slog` | `StateGraph` 编排入站路由与隔离检索 Worker，原生 Go + PostgreSQL 短事务维护状态机、记忆与调度，无隐式 AutoMigrate |
| **前端管理台** | **Vue 3**、TypeScript、Vite、Pinia、Vue Router、TDesign Vue Next、Lucide、ECharts、Vitest | 17 页单页管理控制台，经 `//go:embed all:dist` 编译内嵌至 Go 单二进制，运行期无需 Node |
| **数据库与检索** | **PostgreSQL 17**、`pgvector`、`pg_jieba`、`pg_textsearch` | 统一承载事件账本、好感度、L0–L3 记忆、中文 BM25、向量 HNSW、RAPTOR 树与图谱边表 |
| **对象存储与搜索** | **SeaweedFS 3.79**（可选）、Brave Search API、**OpenSERP `--raw`**（可选） | SeaweedFS 托管表情与插件图片（留空自动回退 PG）；搜索采用 Brave → OpenSERP 纯 HTTP 无浏览器降级链 |
| **QQ 协议层** | **NapCatQQ v4.18.42**（OneBot 11） | 反向 WebSocket `/onebot/v11/ws` 优先（兼容正向 WS），并直连 9 项原生个人形象与 QQ 空间 Action |
| **AI 模型策略** | 全远程 API Key 调用（OpenAI 兼容接口 + Cohere 兼容 `/rerank`） | 支持多 Provider 与 8 角色独立热绑定（`chat`/`router`/`summary`/`memory_extract`/`vision`/`critic` + `embedding`/`reranker`），云端零本地模型推理进程 |
| **外部插件 SDK** | `lunarvow/sdk/external`（纯 Go 标准库） | 独立嵌套 Go 模块、零第三方依赖，内置 `pull`/`http` 双模 Runner、脱敏环形日志与强类型客户端 |
| **容器与交付** | Docker 多阶段构建（Node 22 → Go 1.26 → `scratch` 非 root 镜像）+ Docker Compose | 面向 4 核 4G 云服务器：Core Bot（≤ 512 MiB）+ PostgreSQL 17（≤ 1200 MiB）+ NapCat（≤ 1 GiB）+ 可选 SeaweedFS（256 MiB）+ 可选 OpenSERP（128 MiB） |

---

## 文档导航

- [技术架构设计方案](docs/architecture.md) — 双驱动引擎、好感度与社交规则、四层记忆隔离、统一自驱唤醒、见闻池与外部插件协同架构
- [管理面板与运维入口](docs/admin-console.md) — 17 个管理页面、认证与 CSRF、HTTP API 接口及管理员私聊 `/管理` 命令完整参考
- [外部插件协议 v2.1 与纯 Go SDK 规范](docs/plugin-protocol.md) — `pull`/`http` 协议、Scoped Token 权限、动态 Schema、图文转发与见闻上报接口
- [Go 外部插件 SDK](sdk/external/README.md) — 零第三方依赖嵌套模块 `lunarvow/sdk/external` 使用指南
- [RSI 回复质量与相处习惯](docs/rsi.md) — 夜间评判、个体习惯沉淀、全局风格归纳与在线主动快评机制
- [分阶段实施计划](docs/implementation-plan.md) — 项目阶段总览、目录职责与验证底线

---

## 快速启动（Docker Compose）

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

> 更多环境变量（搜索源、记忆开关、RSI、SeaweedFS、聊天采样参数与 NapCat 固定设备指纹等）请参阅 [.env.example](.env.example)。

---

## 管理员私聊命令速查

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

## 仓库目录结构

| 目录 | 职责说明 |
| --- | --- |
| `cmd/bot/` | 程序入口（`serve` / `migrate` / `check-config` / `healthcheck` / `qq-inspect`）与优雅停机 |
| `internal/config/`、`internal/trace/` | 配置与环境变量校验、中文北京时间脱敏日志与 SSE 环形缓冲 |
| `internal/napcat/`、`internal/qq/`、`internal/qqruntime/` | OneBot 11 客户端与原生形象/空间封装、消息规范化、实时收发循环与协程编排 |
| `internal/router/`、`internal/workflow/`、`internal/model/`、`internal/prompt/` | tRPC-Agent-Go 入站路由与状态图、8 角色模型网关与统一提示词边界隔离 |
| `internal/affinity/`、`internal/redline/`、`internal/calendar/` | 纯 Go 好感度状态机、红线词库钩子与 1900–2100 年公历/农历日历引擎 |
| `internal/worker/` | 上下文隔离的执行单元：`chat/`、`search/`、`sticker/`、`surf/`、`profile/` |
| `internal/memory/`、`internal/rsi/`、`internal/storage/`、`internal/store/` | 四层记忆与压缩检索、RSI 回复评判、PG/SeaweedFS 对象存储与 PostgreSQL 持久层 |
| `internal/scheduler/`、`internal/transport/`、`internal/pluginhost/` | 后台自驱调度器、HTTP API/探针/反连端点与内外置插件宿主 |
| `sdk/`、`sdk/external/` | 内置编译期插件接口与零依赖纯标准库外部 Go 插件 SDK |
| `web/`、`web/admin/` | Vue 3 管理面板源码与 `//go:embed all:dist` 静态资源嵌入包 |
| `migrations/`、`deployment/` | `goose` 显式 SQL 迁移脚本与 PostgreSQL 17 扩展镜像构建文件 |
