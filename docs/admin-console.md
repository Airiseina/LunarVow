# 管理面板与运维入口

管理界面位于 `/`，采用 Vue 3、TypeScript、Vite、Pinia、Hash Router、TDesign、Lucide 与 ECharts，通过 Go `//go:embed all:dist` 内嵌为单二进制运行。

---

## 1. 构建、认证与安全边界

- **前端构建**：在 `web/admin` 执行 `npm ci`、`npm run build`，产物输出至 `web/dist`；Docker 使用 Node 22 多阶段构建，最终运行镜像为 scratch。
- **公开认证接口**：
  - `POST /api/auth/login`：提交用户名与密码，签发 12 小时 `HttpOnly`、`SameSite=Strict` 会话 Cookie，返回 `csrf_token`。
  - `GET /api/auth/session`：通过会话 Cookie 或 HTTP Basic Auth 获取当前身份状态及 CSRF Token。
  - `POST /api/auth/logout`：验证身份与 CSRF 后撤销会话。
- **管理接口鉴权**：`/api/admin/*` 同时支持会话 Cookie 与 HTTP Basic Auth，写操作统一校验 `X-CSRF-Token`；CSP 仅允许同源脚本/样式/字体/图片/Fetch/SSE 与 data 资源，不允许内联脚本。会话保存于进程内存，重启后重新登录。
- **权限边界**：普通好友与群成员无权修改配图、主动私聊、群静默、停止生成等任何运行开关；仅管理员面板或**非匿名管理员本人私聊** `/管理`（`/bot`）可执行运维控制。

---

## 2. 18 个管理页面与核心接口

左侧导航将 18 个页面分为 **运行诊断**、**对话设定**、**关系与记忆**、**日常生活**、**接入扩展** 5 组，内置页面快捷搜索、独立浅色/深色主题（与 TDesign token 同步）以及移动端全宽布局与左侧抽屉菜单。

巡航显示「部分成功」时，可查看原因码和 Sera 的 video 日志。推荐流、热门视频和视频详情独立保护。等待探测表示冷却已结束，下一次真实请求成功后才恢复。

**视频转发测试会真实发送。** 在「多平台网关」选择 B 站平台、视频和已审核绑定的 ≥60 分 QQ 好友。界面调用 `POST /api/admin/gateway/platforms/:id/test/send-video`，选择 `channel=qq` 时返回 `queued` 仅表示进入 QQ 队列，`format=mini_app_ark` 和 `fallback=text` 表示计划的发送方式。请在接收端确认能打开对应视频。若收到链接，参阅[卡片排障](multi-platform-gateway.md#bilibili)。`channel=client` 走 B 站私信及其独立对账流程。

| 路由 / 页面 | 主要接口与功能 |
| --- | --- |
| `/#/dashboard` 运行概览 | `GET /api/admin/status`、`/qq`：服务健康、QQ 连接与运行摘要 |
| `/#/models` 模型配置 | `GET/POST /api/admin/models`、`DELETE /api/admin/models/revisions/:id`、`POST /api/admin/models/probe`、`POST /api/admin/search/probe`、`GET/POST/DELETE /api/admin/providers` |
| `/#/personas` 角色人设 | `GET/POST /api/admin/personas`、`POST /api/admin/personas/:id/activate`、`DELETE /api/admin/personas/:id` |
| `/#/usage` 用量统计 | `GET /api/admin/usage`：北京时间近 30 天按日期/角色/模型聚合 |
| `/#/groups` 群聊管理 | `GET/POST /api/admin/groups`、`GET/POST /api/admin/groups/rhythm`、`POST /api/admin/groups/proactive` |
| `/#/users` 好友关系 | `GET /api/admin/users`、`POST /api/admin/relations`、`GET/POST /api/admin/dm/config`、`POST /api/admin/dm/reset` |
| `/#/memories` 记忆空间 | `GET/POST /api/admin/memories`、`POST /api/admin/memories/recall`、`GET/POST /api/admin/memories/config` |
| `/#/library` 全局知识库 | `GET /api/admin/library`、`GET /api/admin/library/:id/chunks`、`POST /api/admin/library/upload`、`/library/update` |
| `/#/stickers` 表情收藏 | `GET /api/admin/stickers`、`GET /api/admin/stickers/:id/image`、`POST /api/admin/stickers/config`、`/upload`、`/update`、`/scope` |
| `/#/rsi` 回复改进 | `GET/POST /api/admin/rsi`：启停总开关、评判记录、B 站评论表达挖掘、规则发布/回滚、情绪模式切换（AI 每日自动 / 手动锁定）与即时 AI 刷新 |
| `/#/tasks` 后台任务 | `GET /api/admin/tasks`、`/triggers`，`POST /api/admin/triggers`、`/tasks/:id/cancel` |
| `/#/plugins` 插件管理 | `GET/POST /api/admin/plugins`、`GET /plugins/:id`、`/commands`、`/runs`、`PUT /plugins/:id/config`、`/capabilities`、`/schedule`、`POST /token`、`/actions/:actionId`、`POST/DELETE /recipients` 及插件商店 `/plugin-store/*` |
| `/#/gateway` 多平台网关 | `/api/admin/gateway/platforms` 管理平台、能力授权与巡航，`/api/admin/gateway/bindings` 审核绑定。功能测试可取证、发私信或分享视频。 |
| `/#/life-feeds` 星奈见闻 | `GET /api/admin/life-feeds`、`PUT /api/admin/life-feeds/config`、`POST /api/admin/life-feeds/summarize-now`、`POST /api/admin/life-feeds/:id/:action` |
| `/#/schedules` 定时与日程 | `GET/POST /api/admin/schedules`、`POST /schedules/:id/:action`、`/schedules/config`、`/schedules/surf-now`、`POST /api/admin/groups/open-config` |
| `/#/profile` 形象与空间 | `GET /api/admin/profile`、`PUT /profile/config`、`POST /profile/test`、`POST /profile/breakers/:module/reset`、`GET/POST /profile/assets`、`DELETE /profile/assets/:id`、`POST /profile/assets/cleanup`、`GET /profile/assets/:id/image` |
| `/#/audit` 操作审计 | `GET /api/admin/audit`：管理员与系统关键操作审计 |
| `/#/traces` 链路日志 | `GET /api/admin/traces`、`/traces/stream`（SSE 实时脱敏中文日志） |

通用合并转发推送接口：`POST /api/admin/push/forward`（16 MiB 请求体上限、图文安全分包、10 分钟进程内幂等）。

---

## 3. 各模块配置与接口细则

### 3.1 模型配置、服务商与搜索探测
- **多服务商**：`GET/POST/DELETE /api/admin/providers` 维护自定义服务商（`base_url` 支持内网 `http://`、`https://` 及 Query 参数；`api_key` 仅返掩码，编辑留空保留原值；活动绑定引用中不可删除）。
- **9 角色热绑定**：独立绑定 7 个 LLM 角色（`chat`/`router`/`summary`/`memory_extract`/`vision`/`critic`/`digest`）与 2 个检索角色（`embedding`/`reranker`），保存即写入配置版本与审计并热生效，支持删除非激活的历史版本（保留用量与审计记录）。
- `digest`（内容解析）服务于每日简报与见闻，允许独立绑定服务商；选择“跟随摘要”（disabled）或旧版本未配置时使用 `summary`，仍使用独立队列与并发池，无需迁移。
- **连通性探测**：`POST /api/admin/models/probe` 按 `(protocol, provider, model, path)` 去重并发探测（Embedding 返回向量维度、Reranker 实测排序，仅作诊断）；`POST /api/admin/search/probe` 并行实测 Brave 与 OpenSERP 连通性、命中数与耗时。

### 3.2 角色人设
- 支持多套人设创建、编辑、恢复内置默认文案（`sena-v3`）、一键热切换生效与删除（数据库部分唯一索引保证最多一套激活，不可删除生效中人设）。
- 字段包含 `core_prompt`（≤ 4000 字）及可选 `affinity_low_prompt` / `affinity_mid_prompt` / `affinity_high_prompt` / `vision_taste_prompt` / `rsi_anchor_prompt`（各 ≤ 1200 字）。切换人设不递增记忆纪元、不取消在途回复，`model_calls.personality_version` 记录当次人设版本。

### 3.3 群聊管理与好友关系
- **高分群双态节奏**（`GET/POST /api/admin/groups/rhythm`）：配置 60 分 / 100 分活跃窗口（10–7200 秒）、60 分巡检间隔（10–7200 秒）、100 分巡检间隔（5–7200 秒）、微防抖（1–30 秒）与参与度门槛（10–100），60–100 分线性插值；支持单群设分、静默与禁主动开场（`POST /api/admin/groups/proactive`）。
- **主动私聊配置**（`GET/POST /api/admin/dm/config`）：配置 `enabled`、`active_start_hour`（0–23）、`active_end_hour`（0–24，支持跨零点）、`min_idle_hours`（0–168）、60/80/90 分冷却（1–720 小时）、随机延迟上下限（0–180 / ≤360 分钟）与 `daily_global_limit`（1–50）；保存缩短冷却时同步截短符合条件好友的 `next_proactive_after`。
- **疲劳重置与好友开关**：`POST /api/admin/dm/reset` 清零未回计数并解除自动挂起；`POST /api/admin/relations` 修改好感度或 `media_optout` / `proactive_optout`。

### 3.4 记忆空间、召回沙盒与全局知识库
- **L0–L3 检查与热开关**：支持按主体（好友 QQ、`bot` 管理员设定、`bot_self` 星奈见闻沉淀）查询 L0–L3；`GET/POST /api/admin/memories/config` 热调 RAPTOR 与 Graph 开关；管理员新增/编辑的 L1 条目带 `admin_curated` 凭据参与召回与压缩。
- **只读分层召回沙盒**（`POST /api/admin/memories/recall`）：复现聊天 SQL 授权、BM25、向量、RRF 与 Reranker，分层展示 L3 画像、L0 轨迹/情景、L2 索引状态与 L1 阶段候选及空态原因，群聊沙盒支持独立填写发言人 QQ，全程只读无副作用。
- **全局知识库**（`/api/admin/library*`）：仅面向 `BOT_PUBLIC` 文档（最大 256 KiB UTF-8 TXT/Markdown），按章节/段落切分（目标 450、上限 650 字符，长段重叠约 80 字符），可选 `summary` 背景增强（最多 24 块、2 并发）与批量 Embedding（每批 16 块），支持展开切片预览与级联删除。普通用户 QQ 附件仅在当轮只读，绝不入全局库。

### 3.5 表情收藏与低频巡视
- **全局配额与开关**（`POST /api/admin/stickers/config`）：热调 `auto_collect`、`auto_send`、`min_taste_score`（默认 7，1–10）、`max_items`（默认 300，20–5000）、`daily_auto_limit`（默认 20，1–200）、`max_per_message`（默认 3，1–10）、`patrol_enabled`（默认开启）、`patrol_interval_days`（默认 14，1–90）与 `patrol_batch_size`（默认 15，5–50）。
- **先审后存、硬删除与手工豁免**：自动候选经内存清洗与单次 Vision 鉴图达标后才落盘 PG/SeaweedFS；未通过记 30 天拒收指纹；管理员上传或私聊引用收藏豁免自动淘汰；删除执行硬删除并在事务外回收无引用对象。

### 3.6 外部插件、星奈见闻、定时与日程、形象与空间
- **外部插件管理**：内置「已安装插件」与「插件商店」双 Tab，支持接入 `pull`/`http` 插件、通过伴生 `plugin-runner` 一键安装/升级云端托管插件、签发/轮换一次性 Scoped Token、勾选管理员实授能力（`llm_digest` / `pull_read` / `push_forward` / `life_feed` / `profile_write` / `chat_tool`）、渲染动态配置表单（支持分组折叠、多选芯片组、排序与字段级标红 `field_errors`）、查看 15 行脱敏心跳日志、命令队列与推送历史；声明了 actions 的插件可配置「定时触发动作」：启用、选择动作、最多6个北京时间时间点与可选JSON对象参数，保存到 `PUT /api/admin/plugins/:id/schedule` 并热生效。`pull_read`供自主上网拉取素材；`llm_digest`允许插件调用宿主无状态解析模型；`push_forward`允许所有运行时主动推送QQ图文卡片。托管插件自动注入Scoped回连凭据，Token轮换后自动更新Runner并重启运行中进程，失败时面板展示warning；容器插件使用生成Compose中的回连配置。详见 [plugin-protocol.md](plugin-protocol.md)。
- **星奈见闻**（`/#/life-feeds`）：展示最近 100 条来自插件或自主上网的见闻、兴趣分、标签、摘要与第一人称感受，支持立即总结（`POST /api/admin/life-feeds/summarize-now`）、重新总结、丢弃及手动精选至全局知识库。配置卡片热调：
  - `enabled`（收集总开关，默认开启）
  - `promote_threshold`（记忆晋升分数，1–10，默认 7）
  - `hourly_summary_limit`（每小时总结上限，正整数，默认 20）
  - `raw_retention_days`（原文保留天数，正整数，默认 14）
  - `chat_context_limit`（主动发言参考条数，0–20，默认 3）
  - `profile_context_limit`（形象空间参考条数，0–20，默认 8）
  - `external_event_daily_limit`（每日外部见闻主动分享上限，0–50，默认 6）
- **定时与日程**（`/#/schedules`）：
  - **群主动开场配置**（`POST /api/admin/groups/open-config`）：`enabled`（默认关闭）、作息窗（支持跨零点）、`daily_limit`（1–50，默认 3）、`min_idle_minutes`（30–10080，默认 720）、三档冷却与随机延迟，支持一键立即评估。
  - **节日、提醒与自主上网配置**（`POST /api/admin/schedules/config`）：`festival_enabled`、`festival_daily_limit`（1–300，默认 30）、内置节日开关与零点问候、`reminder_pending_limit`（1–100，默认 5）、`surf_enabled`（默认关闭）、`surf_runs_per_day`（1–24，默认 3）、`surf_items_per_run`（1–10，默认 2）、`surf_window_start` / `surf_window_end`（默认 10 / 22）及上网兴趣模式（`mixed` / `custom_only` / `persona_auto`）、自定义兴趣列表与排除话题，支持点击「立即上网一次」（`POST /api/admin/schedules/surf-now`）。
  - **日程管理**：支持按类型/状态筛选（最多 200 条）、手动创建（群提醒必填发起人 QQ）、立即触发与取消。
- **形象与空间**（`/#/profile`）：
  - 原生 NapCat 能力独立开关（默认全部关闭）与一键开启；支持资料与空间双独立熔断状态展示及手动恢复（`POST /api/admin/profile/breakers/:module/reset`）；发说说支持纯情绪短句与仅配表情包/图片的纯图说说，且 Bot 自身动态不再写入群聊/私聊或作为开场话题（好友动态回访照常保留）。
  - 频率、作息与头像池热调：头像/个签/在线状态/个人资料/空间资料间隔（均 ≥ 1 小时，默认 168 / 72 / 6 / 72 / 336）、每日说说（1–10，默认 1）、每日点赞（1–50，默认 15）、每日评论（1–20，默认 5）、互动随机延迟（0–120 分钟，默认 5–40）、头像候选上限（1–10，默认 10）、上网收录审美门槛（7–10，默认 8）、定期清理开关与周期（7–180 天，默认 30）及作息窗（支持跨零点，默认 09–23）。
  - 头像素材库上传、鉴权预览、单张删除与手动清理（单张 ≤ 2 MiB，保留动图），最近 30 条高分好友动态展示（含好友 QQ、实时好感度分数、说说 `tid`、发布时间与一键 AI 赞评测试），以及 `direct` / `ai` 双模式结构化动作即时测试（`POST /api/admin/profile/test`；手动测试跳过常规冷却、日上限和作息窗，仍严格遵守已保存开关、熔断、好友资格与视觉审图，参数详见 [napcat-actions.md](napcat-actions.md)）。

---

## 4. 管理员私聊命令与后台任务队列

所有控制命令仅在**非匿名管理员本人私聊**识别，支持中英文参数混用：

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

- 引用图片发送 `收藏表情：标签1 标签2 | 可选描述`（兼容英文冒号）可手动入池。
- 面板触发按钮与私聊 `/管理 触发` 共用持久队列 `admin_triggers`，按任务类型（`memory`、`group`、`group_open`、`dm`、`rsi`、`sticker_patrol`）独立并发消费，避免耗时任务阻塞其他任务。

---

## 5. 日志与实时链路追踪

- 默认中文 `text` 格式、北京时间（可用 `LUNARVOW_LOG_LEVEL` / `LUNARVOW_LOG_FORMAT` 切换 `json`），同步输出至控制台与最近 200 条环形缓冲，供 `/api/admin/traces/stream` SSE 实时推送（慢客户端不阻塞主链路）。
- 日志统一脱敏：`private_only` 或敏感正文显示 `[私密正文已隐藏, 长度=X]`，API Key、Token、Cookie 与密码绝不输出。
