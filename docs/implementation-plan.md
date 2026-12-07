# 拟人化 QQ 机器人分阶段实施计划（Go + tRPC-Agent-Go + PostgreSQL）

本计划与 [技术架构设计方案](architecture.md) 及 [外部插件协议 v2.1 与纯 Go SDK 规范](plugin-protocol.md) 保持一致，面向 **4 核 4G 云服务器 + 本地电脑可选 Go 插件（`pull` 模式免 FRP）** 的部署目标。

> **当前代码基线**：数据库迁移当前版本为 **4**（基线 `00001_init.sql` + 插件商店 `00002_plugin_store.sql` + 形象/空间与自主上网升级 `00003_profile_and_surf_upgrade.sql` + HTTP 插件定时转发 `00004_plugin_forward_schedule.sql`），云端核心底座、四层记忆、外部插件平台 v2.2 与纯标准库 Go SDK、HTTP 插件北京时间定时自动拉取转发、星奈见闻池与可配置条数、可控兴趣自主上网、统一主动与日程/节日/生日唤醒、纯 NapCat 4.18.42 个人形象与 QQ 空间（含好友定向动态补拉、双模式测试、头像候选库上限与定期清理、新动态触发主动私聊）及 17 页 Vue 3 管理台均已实现；独立外部 Go 业务插件生态（如 `bili-watcher`）属于主仓外独立仓库的后续演进阶段。

---

## 1. 阶段总览与仓库骨架

### 1.1 阶段总览

| 阶段 | 核心交付目标 | 运行位置 | 当前状态 |
| :--- | :--- | :--- | :--- |
| **阶段零：底座与骨架** | 4C4G 资源基线、PG 17 三扩展镜像、五容器 Compose（NapCat 固定设备指纹 + 512 MiB shm）、Go 工程骨架与 `goose` 显式基线迁移（`00001_init.sql`） | 4C4G 云服务器 | ✅ 已完成 |
| **阶段一：核心聊天闭环** | NapCatQQ 正/反向 WS 接入、纯 Go 好感度与幂等流水、严格互斥入站路由、Thread/Topic 软分轨、1–3 自然短气泡与纯表情回复、高分群双态队列、Brave → OpenSERP 搜索、图文与文本附件阅读 | 4C4G 云服务器 | ✅ 已完成 |
| **阶段二：四层记忆与混合检索** | L0 热/冷表与跨期情景 `memory_episodes`、L1 四种笔记/卡片、L2 RAPTOR/图谱及面板热开关、L3 开局导航、pgvector + BM25 + Reranker 混合检索、凌晨压缩与日间增量维护、分层只读召回沙盒 | 4C4G 云服务器 | ✅ 已完成 |
| **阶段三：运维台、质量进化与拟人化自主生活** | 表情先审后存/双重去重/SeaweedFS/低频巡视、17 页 Vue 3 单二进制管理台、多 Provider 与 8 角色热绑定、多套热切换人设（`sena-v3`）、管理员全局知识库、RSI 评判与风格进化、外部插件平台 v2.1 与纯标准库 Go SDK (`sdk/external`)、统一见闻池 `bot_life_feeds`（含四项管理员可配置条数）、定时自主上网、统一主动私聊/群开场/日程/节日/生日/外部事件唤醒、纯 NapCat 4.18.42 形象与 QQ 空间（双独立熔断） | 4C4G 云服务器 | ✅ 已完成 |
| **阶段四：外部 Go 插件生态（独立仓库）** | 基于 `sdk/external` 开发本地 `pull` 模式 Go 版 `bili-watcher`（调 `kukemc/bili-cli` 仅采集原始素材，免 FRP、零模型 Key）及将外部业务生产器统一迁移至 Go SDK | 本地电脑 + 云端协同 | 🧭 待实施（独立仓库） |

### 1.2 核心代码目录

- `cmd/bot/`：程序入口（`serve` / `migrate` / `check-config` / `healthcheck` / `qq-inspect`）与优雅停机。
- `internal/config/`、`internal/trace/`、`internal/diagnostics/`：配置校验、中文北京时间脱敏日志/200 条 SSE 环形缓冲与探针。
- `internal/napcat/`、`internal/onebot/`、`internal/qq/`、`internal/qqruntime/`：OneBot 11 客户端与原生形象/空间封装、文件只读 URL 获取、好友缓存、自然短气泡、消息规范化与实时收发编排。
- `internal/model/`、`internal/prompt/`、`internal/workflow/`、`internal/jsonobject/`：8 角色模型网关、tRPC-Agent-Go 适配、统一提示词边界隔离与宽容 JSON 解析。
- `internal/affinity/`、`internal/redline/`、`internal/calendar/`、`internal/router/`：纯 Go 好感度状态机、红线钩子、1900–2100 年公历/农历日历引擎与入站状态图。
- `internal/worker/`：上下文隔离的执行单元，包含 `chat/`、`search/`、`sticker/`、`surf/`、`profile/`。
- `internal/memory/`、`internal/rsi/`、`internal/storage/`、`internal/store/`、`internal/scheduler/`：四层记忆与压缩、RSI 评判、PG/SeaweedFS 对象存储、PostgreSQL 持久层与按类型并行后台调度器。
- `internal/transport/`、`web/`、`web/admin/`：HTTP 探针、反向 WS 端点、Cookie/Basic+CSRF 管理接口、`/api/plugins/v1` 插件接口与 17 页 Vue 3 / TDesign 内嵌管理面板。
- `internal/pluginhost/`、`sdk/`、`sdk/external/`：内置插件宿主、外部容器插件平台 v2.1 与零第三方依赖外部 Go 插件 SDK。
- `migrations/`、`deployment/`：`goose` 显式基线迁移 SQL（`00001_init.sql`）与 PostgreSQL 17 扩展镜像构建文件。

---

## 2. 阶段四规划：独立仓库 Go 插件生态

利用本地家庭宽带 IP 优势与 `sdk/external` 的 `pull` 模式，在独立仓库构建业务采集插件：

1. **Go 版 `bili-watcher`（`pull` 模式）**：本地调用 `kukemc/bili-cli` 低频拉取推荐流与视频摘要/字幕/弹幕/画面图，本地 SQLite 30 天 `bvid` 去重后通过 `Client.ReportLifeFeed` 上报原始素材至云端大脑总结（插件零 LLM Key、免 FRP）；电脑关机心跳自然中断，云端聊天与其余调度不受影响。
2. **既有外部生产器 Go 化**：按需将外部热点简报等生产器迁移至 `github.com/Airiseina/LunarVow/sdk/external`，统一复用动态 Schema 表单、15 行脱敏心跳日志与云端能力接口。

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
- **消息互斥与群节奏**：85 分群未 `@` 消息仅入队不直通，`@` 已回消息不二次巡检；群主动开场连续未回不挂起，按正常冷却继续评估且不污染群巡检水位。
- **好感度幂等**：同一消息重推 3 次好感度仅结算 1 次，群聊中非好友不加个人好感分。
- **隐私硬隔离**：群聊、自主上网、QQ 空间说说与好友空间评论在 SQL 层 100% 隔离 `private_only` 记忆；生日/纪念日仅发本人私聊。
- **索引开关与零外调**：`raptor_enabled=false` / `graph_enabled=false` 时对应远程调用严格为 0；`surf_enabled=false` 时无搜索词生成或搜索调用。
- **风控熔断隔离**：个人形象与 QQ 空间双独立熔断，任一子模块命中风控或连续失败 2 次立即暂停并告警管理员，核心聊天链路零受影响。
