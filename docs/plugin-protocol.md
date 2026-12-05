# 外部插件协议 v2

外部插件部署在独立仓库和进程/容器。云端只提供注册、配置、动作队列、目标策略、图文转发和回执，不执行插件代码或宿主机命令。内置编译期插件继续使用原 SDK。业务容器仅通过通用插件协议接入，不在主程序内执行具体业务。

## 接入与认证

管理员在「插件管理 → 接入新插件」选择：

- **pull**：适用于本地电脑/NAT。填写 ID、名称及可选仓库地址，保存一次性返回的 `plugin_token`。插件启动注册，此后每隔不超过 30 秒心跳，获得最新配置和动作。
- **http**：填写服务根地址和可选服务 Bearer Token。云端读取 `{endpoint_url}/manifest`，据此识别 ID、Schema 和操作。支持 Docker 内网 HTTP、URL 路径前缀及 Query 参数。配置与操作由云端直接发送到插件 HTTP 服务。

管理员接口沿用 Cookie/Basic + CSRF。插件接口仅接受 `Authorization: Bearer <plugin_token>`；Token 的 SHA-256 存入 `external_plugins.token_hash`，每个 Token 只授权一个插件，不能访问管理员配置或其他插件。查询/请求中提供的 `plugin_id` 必须与 Token 绑定 ID 相同。Token 可在面板轮换，旧 Token 立即失效。

HTTP 服务的可选**出站服务 Token**与入站 Plugin Token 分开。出站 Token 需要供重启后的云端继续调用，按现有 Provider 凭据模式保存在数据库 `endpoint_token` 中；管理列表、推送历史和日志均不返回该值。请保护数据库及备份。

独立插件建议采用以下环境变量（均为示例占位，无真实凭据）：

```text
LUNARVOW_BASE_URL=https://bot.example.com
LUNARVOW_PLUGIN_ID=daily-report
LUNARVOW_PLUGIN_TOKEN=<面板生成的一次性 Token>
```

## Manifest 和通用 Schema

```json
{
  "plugin_id": "daily-report",
  "name": "每日资讯",
  "version": "2.0.0",
  "description": "在独立容器收集和整理公开资讯",
  "repo_url": "https://example.com/plugins/daily-report",
  "capabilities": ["push_forward"],
  "fulfills": ["daily_report"],
  "config_schema": {
    "topics": {"type":"list", "item_type":"string", "title":"关注主题", "default":["科技","游戏"]},
    "push_times": {"type":"list", "item_type":"time", "title":"推送时间", "default":["08:00","20:00"]},
    "fetch_at": {"type":"time", "title":"抓取时间（北京时间）", "default":"07:30"},
    "report_at": {"type":"time", "title":"汇报时间（北京时间）", "default":"08:00"},
    "count": {"type":"int", "title":"条数", "min":1, "max":20, "default":8},
    "temperature": {"type":"float", "default":0.5, "min":0, "max":2},
    "images": {"type":"bool", "title":"配图", "default":true},
    "format": {"type":"select", "options":["short","full"], "default":"short"},
    "model_provider": {"type":"string", "special":"select_provider", "default":""},
    "api_key": {"type":"secret", "title":"外部服务密钥", "default":""},
    "sources": {"type":"list", "item_type":"object", "title":"信源", "default":[], "items":{
      "name":{"type":"string", "default":""},
      "url":{"type":"string", "default":""},
      "enabled":{"type":"bool", "default":true}
    }},
    "summary": {"type":"object", "items":{"language":{"type":"string", "default":"中文"}}}
  },
  "actions":[{"id":"refresh", "label":"立即抓取", "description":"执行一次采集与整理"}]
}
```

Schema 字段支持 `string/int/float/bool/time/select/secret/list/object`，可附 `title/hint/default/options/min/max/items/item_type/special`。对象的 `items` 是子字段映射，列表用 `item_type` 指明元素类型，对象列表再提供 `items`。下拉 `options` 可为标量或 `{label,value}`。时间为 `HH:MM`；数值按类型及上下限校验。

每次注册仅补齐缺失的默认值，已有 `false`、`0`、空字符串和空数组均保留。`special: select_provider` 只向管理员展示已配置服务商名称，不向插件下发主程序 Provider 密钥。`secret` 在面板使用密码输入框；插件自己的配置密钥仍会在其授权的配置响应中下发，不应写入日志或推送摘要。

## 通用能力声明 `fulfills`

`fulfills` 是可选字符串数组，省略或 `null` 按空数组保存。它仅作为插件声明的扩展元数据注册、存储与读取，不触发主程序中的业务表写入或特殊调度。业务之间的协作由独立插件自行实现。

所有业务扩展（含本地/云端简报）一律通过协议 v2 作为独立容器接入。主程序不内置此类业务的采集、总结、调度、配置页或兜底。未接入插件时，后台只显示通用插件管理能力。HTTP 接入可在云端独立容器中执行，pull 接入适用于本地电脑与 NAT。

接入时插件 ID 与现有外部插件重复返回 HTTP 409「插件 ID 已存在」；与编译期内置插件冲突返回 HTTP 409「插件 ID 已被内置插件使用」，HTTP 探测所得 ID 同样适用。

## 插件接口 `/api/plugins/v1`

所有响应均为 JSON，以下接口均要求插件 Bearer Token，无需管理员账号或 CSRF。

| 方法与路径 | 请求 | 响应 |
| --- | --- | --- |
| `POST /register` | Manifest，可直接提交或放入 `manifest` 字段 | `plugin_id, enabled, config_version, config_values` |
| `POST /heartbeat` | 可选 `plugin_id,status,summary` | 上述配置快照，以及 `pending_commands` |
| `POST /commands/:cid/finish` | `state: completed/failed, result` | `saved: true` |
| `POST /push` | 下文通用图文推送 | `run_id,state,duplicate,delivery_report` |
| `GET /runs` | 可选与 Token 相同的 `plugin_id` 查询参数 | `runs`，最近 20 次记录 |

启动时注册，常驻时每 30 秒心跳。插件收到 `enabled=false` 时跳过后续业务执行和推送，继续轻量心跳以获知重新启用。配置版本改变后替换本地配置快照，后续任务使用新值；无需重启云端。插件自行实现本地作息、采集与生成，不把业务规则塞回云端。

`pending_commands` 每条含 `id,action_id,payload,state` 等字段。领取时数据库从 queued 原子转为 running，同一条动作不会被并发心跳重复领取；执行后回报 completed 或 failed。每条回执同时检查 source、插件 ID 和命令 ID。插件应记录已执行命令 ID，避免本地重启重复副作用；未知或已结束的命令回报会返回输入错误，可查询面板确认。

## 通用图文推送

```json
{
  "idempotency_key":"daily-report:2026-12-04",
  "trigger_kind":"scheduled",
  "title":"今日公开资讯",
  "item_count":1,
  "nodes":[{"name":"每日资讯","text":"标题、摘要与来源链接","images":["http://media:8888/image.gif"]}],
  "fallback_text":"精简文本",
  "summary_json":{"title":"今日公开资讯","items":[{"title":"新闻标题","summary":"纯文本摘要"}]}
}
```

Body 最多 16 MiB，图片最多 15 张，单张 base64 解码后不超过 2 MiB。支持无内嵌凭据的 HTTP(S) 或 `base64://` 图片。启用 SeaweedFS 时内联图事务外托管到 `plugins/` 目录，否则保留 base64。归档只存纯文本 `summary_json`，不得放图片体。

发送目标为必选管理员与该插件已启用的额外目标；负分、禁用群和非好友策略仍在 Go 层校验，不写聊天轨迹、好感度、主动疲劳或 RSI。

同一 source/插件下非空幂等键只创建一个 run。初次与重复均返回 200，通过 `duplicate` 区分；重复请求可能仍为 sending，之后用 `/runs` 对账。只有目标的完整卡片全部 confirmed 才代表该目标确认送达；partial 或 unknown 不能当成完整送达。失败后不要换幂等键盲目重发整期，先检查逐目标回执。

## HTTP 插件服务契约

| 云端调用 | 插件行为 |
| --- | --- |
| `GET /manifest` | 返回 Manifest JSON |
| `PUT /config` | 接收 `enabled,config_version,config_values`，保存快照并返回成功状态 |
| `POST /actions/:actionId` | 接收 `command_id,payload`，返回 `{state:"completed"或"failed",result:"简要结果"}` |

这些 HTTP 调用都发生在数据库事务外，设有独立 15 秒上限。配置首先持久化并递增版本；若远端同步失败，面板明确返回错误，可再次保存重试。动作记录无论成功失败都会保留。管理员停用开关仍由云端推送网关强制执行。

## 管理员控制面

| 接口 | 用途 |
| --- | --- |
| `POST /api/admin/plugins` | 创建 pull 槽位或探测 http 服务，返回一次性 Token |
| `POST /api/admin/plugins/:id/token` | 轮换 Token |
| `PUT /api/admin/plugins/:id/config` | 校验并保存动态配置 |
| `POST /api/admin/plugins/:id/actions/:actionId` | 下发动作，返回 command_id |
| `GET /api/admin/plugins/:id/commands` | 最近命令及回执 |

旧 `/api/admin/plugins/register` 与逐插件 `/push` 保留管理员认证兼容。新插件应使用独立 Token 和 `/api/plugins/v1`。

## 独立容器部署

业务插件应在自己的仓库维护代码、依赖与 Compose，排除真实凭据和运行数据。已迁出的生产器按本协议注册、心跳、推送和查询回执，并声明自己的 Schema 与 actions；主仓不再包含任何业务插件实现。

`list<time>` 的每项使用时间输入框，格式为 `HH:MM`，新增项默认 `08:00`；对象内无显式默认值的 time 字段同样默认 `08:00`。插件若未声明 config_schema 或 actions，详情页会显示对应提示。
