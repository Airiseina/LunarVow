# LunarVow 本地热点简报插件

Python 3.11+ 独立程序，运行在个人电脑。采用 TrendRadar 的 **NewsNow 热榜 + RSS + 显式关键词过滤**思路，增加按板块的事件聚类、事实总结和本地配图，通过 LunarVow 的 `/api/admin/briefing/ingest` 推送成品。无需运行完整 TrendRadar、MCP 服务、数据库服务器或浏览器。

默认北京时间 **21:15** 执行，早于云端默认 **21:30**。电脑关闭、休眠错过任务或本地推送失败时，云端 `cloud_fallback` 继续工作。此目录的 Compose 应部署在本地电脑。

## 目录

```text
hot-briefing/
├── .env.example                 # 模型、云端认证、代理、X List ID
├── config/sections.yaml         # 唯一板块/信源/关键词配置
├── docker-compose.yml           # 生产器 + 可选 RSSHub（profile x）
├── Dockerfile
├── requirements.txt
├── lunarvow_briefing/
│   ├── config.py                # 配置、关键词与数据类型
│   ├── net.py                   # HTTP超时、大小限制、代理
│   ├── sources.py               # NewsNow、RSS/Atom、正文与图片发现
│   ├── llm.py                   # 事件归并选题 → 分板块事实总结
│   ├── images.py                # Pillow 压缩、每条2张/全期15张
│   ├── state.py                 # SQLite：72h指纹、回执、X抓取预算
│   ├── client.py                # Basic Auth、CSRF、摄入与回执核对
│   ├── pipeline.py              # 流水线、JSON/Markdown/图片预览
│   ├── demo.py                  # 纯回环HTTP演示，无外部账号依赖
│   └── __main__.py              # CLI、北京时间调度
└── tests/test_briefing.py
```

## 先准备云端

1. 云端 LunarVow 已显式应用迁移 `00029`，并运行支持本地简报摄入的版本。
2. 管理面板「热点简报」选择「本地优先、未推时云端兜底」，云端时间例如 `21:30`。
3. 配好管理员 QQ 与额外目标。插件不维护第二份收件人名单，所有分发及好友/禁用群/负分检查沿用云端。

首次填写本目录 `.env`：

| 配置 | 填写方式 |
| --- | --- |
| `LUNARVOW_BASE_URL` | 云端管理接口根地址，如 `https://bot.example.com` |
| `LUNARVOW_ADMIN_USERNAME/PASSWORD` | 与管理后台相同的账号密码 |
| `LLM_BASE_URL` | OpenAI兼容API基础路径，如 `https://api.openai.com/v1` 或内网HTTP网关 |
| `LLM_API_KEY`、`LLM_MODEL` | 自己可用的远程模型凭据与模型名称 |
| `BRIEFING_HTTP_PROXY` | 抓取、图片和模型请求使用的本地HTTP代理，可留空 |
| `LUNARVOW_HTTP_PROXY` | 云端管理接口单独配置代理，默认直连 |
| `BRIEFING_SCHEDULE` | 北京时间 `21:15`；可写 `09:00,21:15` 作为每天两次尝试 |

定时日报使用 `briefing:YYYY-MM-DD`。当天已确认送达后，后续定时尝试跳过重复采集；同一天的第二个时间是备用尝试，不会创建另一份晚报。手动运行使用 `briefing:manual:<北京时间时间戳>`，不占用云端当日定时名额。

`.env`、运行数据与图片预览已加入本目录 `.gitignore`。模型调用、SQLite、下载和图片处理均在本地；所有模型仍通过远程 API 调用。

## 原生 Python 启动

在本目录执行。Windows PowerShell：

```powershell
Copy-Item .env.example .env
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements.txt
# 编辑 .env 后：先预览，再执行一次真实推送
.\.venv\Scripts\python.exe -m lunarvow_briefing --once --dry-run
.\.venv\Scripts\python.exe -m lunarvow_briefing --once
# 常驻等待下一个定时时刻
.\.venv\Scripts\python.exe -m lunarvow_briefing
```

Linux：

```bash
cp .env.example .env
python3 -m venv .venv
.venv/bin/python -m pip install -r requirements.txt
.venv/bin/python -m lunarvow_briefing --once --dry-run
.venv/bin/python -m lunarvow_briefing
```

`--dry-run` 正常情况下仍抓真实信源并调用远程模型，只是不访问任何 LunarVow 云端接口，也不登记已推指纹。完全离线且无需任何密钥的演示：

```bash
python -B -m lunarvow_briefing --once --dry-run --mock
```

该演示通过回环 HTTP 提供 RSS、NewsNow、正文、图片和两次模型阶段；故意让 X 返回 `429`。预览默认输出到 `data/previews/`，包括 JSON、Markdown 和相对路径 JPEG 图片。可用 `--output /path/to/previews`、`--data-dir /path/to/state` 改位置。mock 数据全部是演示事实，不会推送到 QQ。

Windows 任务计划程序 / Linux cron 也可只启动一次：

```bash
python -m lunarvow_briefing --once --scheduled
```

把工作目录设为本目录，使用虚拟环境 Python 的绝对路径，设定北京时间 `21:15`。任务计划程序关闭“错过后立即补跑”；常驻调度器启动时只等待未来时刻，休眠后迟到超过10分钟的任务会跳过，没有离线补发队列。

## 本地 Docker Compose

复制并填好 `.env` 后，不需要 X 时：

```bash
docker compose up -d --build
docker compose logs -f briefing
```

需要本地 RSSHub / X List 时：

```bash
docker compose --profile x up -d --build
docker compose logs -f briefing rsshub
```

不启动常驻服务的验证与手动预览：

```bash
docker compose run --rm -v ./tests:/app/tests:ro briefing python -B -m unittest discover -s tests -v
docker compose run --rm briefing python -m lunarvow_briefing --once --dry-run --mock
docker compose run --rm briefing python -m lunarvow_briefing --once --dry-run
```

容器数据使用 `briefing_data` 卷；可用 `docker compose cp briefing:/app/data/previews ./preview-export` 导出预览。板块配置只读挂载，每次定时运行会重新读取；修改 `.env` 后用 `docker compose up -d` 重建相关服务使环境生效。

Docker 内访问宿主机代理时，填写 `BRIEFING_HTTP_PROXY=http://host.docker.internal:7890`。RSSHub 使用自己的 `RSSHUB_PROXY_URI`。Compose 已为 Linux 配置 `host-gateway`；代理需要允许来自 Docker 网桥的连接。`NO_PROXY` 支持为自建内网网关补充直连主机名。

## X / Twitter List

1. 为不同板块创建 List，把 URL `https://x.com/i/lists/<id>` 中的 ID 填入 `X_AI_LIST_ID`、`X_PRODUCT_LIST_ID`、`X_GAME_LIST_ID`。也可以直接在 `sections.yaml` 添加更多 RSS 源。
2. 本地 RSSHub 配置可用的 `TWITTER_AUTH_TOKEN`（自己获授权会话的 `auth_token` Cookie）；Compose仅将该值注入RSSHub，插件不会把它加入模型请求或云端推送。
3. 原生 Python 默认访问 `http://127.0.0.1:1200/twitter/list/<id>`；Compose 内自动使用 `http://rsshub:1200`。连接已有 RSSHub 时修改 `RSSHUB_BASE_URL` 或 `RSSHUB_DOCKER_URL`。

缺少 List ID 时仅跳过对应 X 源。每个已配置 List 在滚动24小时最多请求两次，失败也计入次数；RSSHub 不自动重试，缓存12小时，不部署 Redis 或浏览器。限流、鉴权失败、超时、RSSHub 未启动都只记录告警，该源本轮为空，其余热榜/RSS继续生成。手动访问 RSSHub 路由不计入插件的 SQLite 请求预算。

模板把 X List 视为官方账号集合，设置 `first_party: true`；如果混入媒体或转述账号，改为 `false`。X 的实际可用性取决于账号及上游状态；无需 X 也能运行整个插件。

## 自定义板块、信源与过滤

只编辑 `config/sections.yaml`：

```yaml
sections:
  - name: 我的开发日报
    priority: 10
    max_items: 4
    keywords: ["+AI", "!广告", 模型, 开源]
    sources:
      - {kind: newsnow, platform: github-trending-today, name: GitHub}
      - {kind: rss, url: "https://huggingface.co/blog/feed.xml", name: Hugging Face, first_party: true}
```

- `priority` 越小越靠前，概览顺序、选题与图片分配均按此顺序。默认提供要闻、模型发布、产品应用、开发生态、行业动态、二次元与游戏六个板块。
- `max_items` 是该板块最终新闻上限；建议每板块3～4条，以保持单次模型输入精简。
- `newsnow` 和 `trendradar_hot` 是同一个 NewsNow API 协议的两个别名，`platform` 使用上游平台 ID；`NEWSNOW_API_URL` 可指向自部署服务。
- `rss` 支持 RSS/Atom。`first_party: true` 用于官网、原作者、官方公告，原始链接优先保留。
- 普通关键词为“任一命中”；所有 `+` 词必须命中；任意 `!` 词命中即排除。作用于标题和源摘录，空数组不过滤。本插件实现这三种显式规则，不解析 TrendRadar 完整的正则、别名和词组文件。
- 信源 `enabled: false` 可暂时停用。RSS 默认只取72小时内的已知日期条目，`max_age_hours: 0` 可关闭该源的新鲜度限制。
- `settings.max_candidates` 默认80，`per_source_limit` 默认20。先合并重复URL、核对72小时已推指纹，再按板块轮流分配候选，防止最后一个板块完全失去输入。

## 总结、图片与云端协议

流水线：采集 → URL/标题指纹过滤 → 第一阶段模型归并同一事件并选板块 → 为选中事件抓正文 → 第二阶段模型生成中文事实摘要 → 本地图片处理 → 预览/云端摄入。

正文抓取设置6秒超时，失败保留原摘录。单个来源失败、单条 JSON 新闻无效或某张图下载失败均单独跳过。模型响应支持 JSON 围栏及 `<think>`/`<analysis>` 段。链接和配图引用映射到输入候选，模型新增的链接不会进入成品；同事件优先保留官网/文档/原帖，最多3个URL。第一阶段失败时按规范化标题保守归并后继续总结，第二阶段失败只跳过该板块。

图片会过滤已知头像路径、图标和追踪像素；实际解码后小于160×90的图略过。保留新闻文字，图片缩放至长边≤1080px、JPEG quality=82，仍超过300 KiB时继续缩小。GIF使用首帧，透明图铺白底；单条最多2张，全期严格最多15张，前面板块优先。JSON 中使用标准 `base64://`，NapCat无需访问外网图片。

成品仅包含云端规定字段：

```json
{
  "idempotency_key": "briefing:2026-12-03",
  "title": "LunarVow 热点简报 · 2026-12-03",
  "trigger_kind": "scheduled",
  "sections": [{
    "name": "要闻",
    "items": [{
      "title": "精炼中文标题",
      "lead": "一句话导语",
      "detail": "包含关键数据、版本、时间和适用范围的事实摘要",
      "urls": ["https://example.com/original"],
      "source": "官网 / X",
      "images": []
    }]
  }]
}
```

客户端先携带 Basic Auth 调用 `GET /api/auth/session` 获取 `csrf_token`，再用同一 Basic Auth、`X-CSRF-Token` 和 `application/json` 调用 `POST /api/admin/briefing/ingest`。请求体校验16 MiB上限，读取超时60秒。首次入队 `202` 和重复提交 `200 + duplicate:true` 均正常处理；暂时失败仅重试一次，复用相同字节及幂等键。

**入队不等于QQ送达**：SQLite先登记待核对的指纹，不标记已推。下次真实运行通过现有 `GET /api/admin/briefing` 核对回执，任一目标已确认送达后才记入72小时已推表；失败不会占用指纹。该记录仅是回执账本，没有自动重发的离线新闻队列。云端同时负责定时水位推进、概览/目录/详情气泡渲染、图文投递和文本降级。

## 验证

```bash
python -B -m unittest discover -s tests -v
python -B -m lunarvow_briefing --once --dry-run --mock
docker compose --env-file .env.example --profile x config -q
```

轻量测试使用 mock HTTP 服务验证认证顺序、请求格式、202/200 幂等、回执丢失后的同键重试、已接收入队与已确认送达的区别、X故障隔离、配置、72小时去重、JPEG/GIF处理、15张上限与完整 dry-run。真实 API、X 账号和 QQ 投递需要填写自己的配置后验证。

## 上游依据

本目录是独立适配实现，没有复制 TrendRadar 源码或引入其运行时依赖。采集/过滤接口参照：

- [TrendRadar](https://github.com/sansan0/TrendRadar)、[NewsNow 采集器](https://github.com/sansan0/TrendRadar/blob/master/trendradar/crawler/fetcher.py)、[关键词规则](https://github.com/sansan0/TrendRadar/blob/master/config/frequency_words.txt)
- [NewsNow 平台 ID](https://github.com/ourongxing/newsnow/blob/main/shared/sources.json)
- [RSSHub X List 路由](https://github.com/DIYgod/RSSHub/blob/master/lib/routes/twitter/list.ts)、[RSSHub 配置](https://github.com/DIYgod/RSSHub/blob/master/lib/config.ts)
