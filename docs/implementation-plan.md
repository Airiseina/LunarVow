# 拟人化个人机器人分阶段实施计划（Go + tRPC-Agent-Go + PostgreSQL）

本计划与 [技术架构设计方案](architecture.md)、[外部插件协议 v2.4 与纯 Go SDK 规范](plugin-protocol.md) 及 [多平台聚合网关架构与实施指南](multi-platform-gateway.md) 保持一致，面向 **4 核 4G 云服务器 + 本地/容器独立 Go 插件与外部多平台无头客户端（反向连接免 FRP）** 的部署目标。

> **当前代码基线（2026-12-18）** 迁移版本为 `00015`。主仓已实现多平台网关、私信持久队列、身份绑定与视频引用。Sera 以独立服务运行，具体功能取决于在线会话和管理员实授能力。

---

## 1. 阶段总览与仓库骨架

### 1.1 阶段总览

| 阶段 | 核心交付目标 | 运行位置 | 当前状态 |
| :--- | :--- | :--- | :--- |
| **阶段零：底座与骨架** | 4C4G 资源基线、PG 17 三扩展镜像、五容器 Compose（NapCat 固定设备指纹 + 512 MiB shm）、Go 工程骨架与 `goose` 显式基线迁移（`00001_init.sql`） | 4C4G 云服务器 | ✅ 已完成 |
| **阶段一：核心聊天闭环** | NapCatQQ 正/反向 WS 接入、纯 Go 好感度与幂等流水、严格互斥入站路由、Thread/Topic 软分轨、1–3 自然短气泡与纯表情回复、高分群双态队列、Brave → OpenSERP 搜索、图文与文本附件阅读 | 4C4G 云服务器 | ✅ 已完成 |
| **阶段二：四层记忆与混合检索** | L0 热/冷表与跨期情景 `memory_episodes`、L1 四种笔记/卡片、L2 RAPTOR/图谱及面板热开关、L3 开局导航、pgvector + BM25 + Reranker 混合检索、凌晨压缩与日间增量维护、分层只读召回沙盒 | 4C4G 云服务器 | ✅ 已完成 |
| **阶段三：运维台、质量进化与拟人化自主生活** | 表情先审后存/双重去重/SeaweedFS/低频巡视、18 页 Vue 3 单二进制管理台、多 Provider 与 9 角色热绑定、多套热切换人设（`sena-v3`）、管理员全局知识库、RSI 评判与风格进化、外部插件平台 v2.4（含 `chat_tool` 与纯标准库 Go SDK `sdk/external`）、统一见闻池 `bot_life_feeds`、定时自主上网、统一主动私聊/群开场/日程/节日/生日/外部事件唤醒、纯 NapCat 4.18.42 形象与 QQ 空间（双独立熔断） | 4C4G 云服务器 | ✅ 已完成 |
| **阶段四：高并发解耦与独立无头客户端前置** | 主仓落地 LLM 按角色默认 5 并发池、`digest` 可选解析角色（回退 `summary`）、`internal/worker/digest` 64 容量 FIFO 防积压队列、每日简报与见闻总结路由迁移及 `RunLifeFeedConcurrent` 5 并发排空、`chatLoop` 扩容至 5；独立仓库完成 B 站无头客户端 **Sera（BiliCat，`bilicat.v1` + WebUI）** | 云端主仓 + 独立仓库 | ✅ 已完成 |
| **阶段五：多平台聚合网关** | QQ 直连 NapCat，`bilicat.v1` 对接 Sera，`channel.v1` 支持动态发现。已接入私信、绑定、巡航、视频取证与双向分享。 | 云端主仓 + 独立客户端 | 主仓已实现，按平台联调 |

### 1.2 核心代码目录

- `cmd/bot/`：程序入口（`serve` / `migrate` / `check-config` / `healthcheck` / `qq-inspect`）与优雅停机（含 `gateway.Shutdown` 排空解析队列）。
- `internal/config/`、`internal/trace/`、`internal/diagnostics/`：配置校验（含 `model.role_concurrency`）、中文北京时间脱敏日志/200 条 SSE 环形缓冲与探针。
- `internal/napcat/`、`internal/onebot/`、`internal/qq/`、`internal/qqruntime/`：QQ 原生底座（OneBot 11 客户端与原生形象/空间封装、文件只读 URL 获取、好友缓存、自然短气泡、消息规范化与实时收发编排）。
- `internal/gateway/`（阶段五新增）：多平台聚合网关中枢与协议驱动（`bilicat/` 承接 Sera `/bilicat/v1/ws`、`channel/` 承接通用 `/gateway/v1/ws` 动态发现）。
- `internal/model/`、`internal/prompt/`、`internal/workflow/`、`internal/jsonobject/`：9 角色模型网关（每角色独立默认 5 并发池）、tRPC-Agent-Go 适配、统一提示词边界隔离与宽容 JSON 解析。
- `internal/affinity/`、`internal/redline/`、`internal/calendar/`、`internal/router/`：纯 Go 好感度状态机、红线钩子、1900–2100 年公历/农历日历引擎与入站状态图。
- `internal/worker/`：上下文隔离的执行单元，包含 `chat/`、`digest/`（64 容量 FIFO 内容解析防积压队列）、`search/`、`sticker/`、`surf/`、`profile/`。
- `internal/memory/`、`internal/rsi/`、`internal/storage/`、`internal/store/`、`internal/scheduler/`：四层记忆与压缩、RSI 评判、PG/SeaweedFS 对象存储、PostgreSQL 持久层与按类型并行后台调度器（含 `RunLifeFeedConcurrent` 5 并发排空及阶段五平台巡航调度器）。
- `internal/transport/`、`web/`、`web/admin/`：HTTP 探针、反向 WS 端点、Cookie/Basic+CSRF 管理接口、`/api/plugins/v1` 插件接口与 Vue 3 / TDesign 内嵌管理面板。
- `internal/pluginhost/`、`sdk/`、`sdk/external/`：内置插件宿主、外部容器插件平台 v2.4 与零第三方依赖外部 Go 插件 SDK。
- `migrations/`、`deployment/`：`goose` 显式版本迁移 SQL（`00001` ～ `00015`，下一版 `00016`）与 PostgreSQL 17 扩展镜像构建文件。

---

## 2. 阶段五现状与后续联调

当前行为见[多平台聚合网关](multi-platform-gateway.md)。

1. **验证视频分享**。QQ 好友私聊优先发原生 B 站卡片，生成失败或明确拒收时回退链接。B 站私信由 Sera 按能力发送。
2. **开放通用 `channel.v1` 动态发现与按平台刷内容频率**：客户端连接即上报平台能力与巡航配置 Schema，管理员在后台实授能力并按平台独立设置刷视频/刷帖子频率与作息，采集的公开内容进 `bot_life_feeds(origin='gateway')` 经 `digest` 晋升 `bot_self` 公开记忆反哺 QQ 聊天。
3. **独立客户端联调**。按在线会话声明和实授能力验证巡航。抖音、贴吧等客户端按 `channel.v1` 契约独立接入。

---

## 3. 验证与回归底线

### 3.1 必跑验证命令

```bash
# 全仓单元测试与竞态检查
go test -mod=vendor -race -count=1 ./...

# 静态检查（含集成测试构建标签）
go vet -mod=vendor -tags=integration ./...

# PostgreSQL 集成回归（需配置一次性测试数据库端口与密码）
go test -mod=vendor -race -tags=integration -count=1 ./internal/qqruntime

# 外部 Go SDK 独立验证
(cd sdk/external && go test -race -count=1 ./... && go vet ./...)

# 管理后台前端测试与生产构建
(cd web/admin && npm test && npm run build)
```

### 3.2 核心回归红线

- **资源底线**：4C4G 五容器稳定运行，内存峰值 `< 3.2 GB`、无 OOM。
- **并发与队列隔离**：各 LLM 角色默认 5 并发互不阻塞；`digest` 5 槽占满时实时视频摘要 ≤ 4 秒平滑降级不迟发，且 `chat` 仍可立即拿到 5 并发；`RunLifeFeedConcurrent` 租约与 `attempts` 围栏不重复结算。
- **消息互斥与群节奏**：85 分群未 `@` 消息仅入队不直通，`@` 已回消息不二次巡检；群主动开场连续未回不挂起，按正常冷却继续评估且不污染群巡检水位。
- **好感度幂等**：同一消息重推 3 次好感度仅结算 1 次，群聊中非好友不加个人好感分。
- **隐私与跨平台硬隔离**：群聊、自主上网、QQ 空间及所有聚合网关外部平台（B 站/抖音/贴吧）在 SQL 与上下文层 100% 隔离 QQ `private_only` 记忆；聚合网关出站严格按 `outbox → actions → sources` 回发原平台，绝不串台且不污染 QQ RSI 风格学习。
- **索引开关与零外调**：`raptor_enabled=false` / `graph_enabled=false` 时对应远程调用严格为 0；`surf_enabled=false` 时无搜索词生成或搜索调用。
- **风控熔断隔离**：个人形象、QQ 空间及聚合网关各外部平台客户端各自独立熔断并告警管理员，核心 QQ 聊天链路零受影响。
