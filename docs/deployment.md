# LunarVow 部署与故障排查

## 构建与部署

本地构建和启动见 [README](../README.md#本地启动)。目标机使用预构建镜像时，在 `.env` 设置 `LUNARVOW_BOT_IMAGE` 并提前拉取或导入；迁移命令去掉 `--build`，启动时可加 `--no-build`。

如果 Docker 构建容器无法访问 Go 模块代理，在开发机用 Go 1.26 先执行 `go mod vendor`，再构建镜像。Dockerfile 检测到 `vendor/` 后会用本地依赖，且仍需要已缓存或可下载的 Go 基础镜像。更新依赖后要重新生成 `vendor/`。

## 配置

配置只编辑根目录 `.env`，常用字段看 [.env.example](../.env.example) 的注释。bot 通过 `env_file` 读取应用配置；Compose 设置容器内地址，PostgreSQL 管理员密码和 NapCat WebUI Token 由对应容器使用。改了 bot 配置后运行 `docker compose up -d --wait bot` 应用修改。

默认 QQ 关闭，模型为 `mock`，无需填写模型 Key。真实模型配置和切换见 [A3 说明](a3.md)。

`.env` 已被 Git 和镜像构建排除。手填包含 `$` 的值时用单引号保留原值。Linux 上可用 `chmod 600 .env` 限制读取权限；Docker 管理员仍可查看容器环境。检查 Compose 时用 `docker compose config --quiet`，避免输出密钥。

直接用 Go 或 GoLand 启动时，程序本身不自动读取 `.env`。可在运行配置中设置环境变量；旧的 `-config` JSON 与 `*_FILE` 仍兼容，但 Compose 不需要它们。

### 沿用已有数据

若之前使用 `.secrets`，先把原 `postgres_password`、`db_password`、`admin_password`、`napcat_webui_token`、`onebot_token` 的值分别填到 `.env` 的 `LUNARVOW_POSTGRES_ADMIN_PASSWORD`、`LUNARVOW_DB_PASSWORD`、`LUNARVOW_ADMIN_PASSWORD`、`LUNARVOW_NAPCAT_WEBUI_TOKEN`、`LUNARVOW_QQ_TOKEN`。旧 JSON 里的账号、禁用群和模型配置可按模板填入对应字段。

保留原 Compose 项目名与命名卷。升级已有 A1 部署时先停止 bot 并备份数据库，再用新镜像运行 `migrate up`。PostgreSQL 初始化脚本只在新卷执行；仅改 `.env` 不会更改已有用户密码。确需轮换时，先用 `docker compose exec postgres psql -U postgres -d lunarvow` 进入交互会话，按需执行 `\password lunarvow` 或 `\password postgres`，再同步更新 `.env` 并重建相关容器。

## 登录 NapCat 与访问控制台

NapCat 是当前 QQ 接入方案，[SnowCatQQ](snowcat-evaluation.md)作为备选。NapCat 的登录状态和网络配置保存在命名卷中。已有 WebUI 密码以卷中的配置为准；修改 `.env` 的 `LUNARVOW_NAPCAT_WEBUI_TOKEN` 不会覆盖它。A2 使用正向 WebSocket，单独启用 A1 的 HTTP 状态探测才需要在 WebUI 中创建 HTTP 服务端，并填写 `LUNARVOW_QQ_STATUS_URL=http://napcat:3000/get_status`。

在远程机部署时，在本机开 SSH 转发：

```bash
ssh -N -L 18080:127.0.0.1:18080 -L 16099:127.0.0.1:16099 user@host
```

端口按实际 `.env` 调整。两个 WebUI 默认只在宿主机的 127.0.0.1 上发布，PostgreSQL 和 OneBot 不向宿主发布。不要把 Basic Auth 入口改为直接对公网提供 HTTP。NapCat 自身的启动日志可能含登录 URL 或二维码，仅在受控终端查看。

## 诊断与空载资源

| 现象 | 检查 |
| --- | --- |
| 进程无法启动 | `docker compose logs bot`，按 `invalid_config` 下的字段提示补配置 |
| `/healthz` 200，`/readyz` 503 | 登录状态页。DB `schema_pending` 时运行迁移；DB `unavailable` 时检查容器和数据库密码；DB `schema_newer` 时使用匹配版本的 bot |
| QQ `offline` | OneBot 明确报告离线；检查 QQ 登录。若为 `unavailable`，检查 NapCat、WebSocket 地址与 Token |
| QQ 账号不匹配 | 核对 `LUNARVOW_QQ_ACCOUNT_ID` 与 NapCat 登录的账号 |
| 出站 `unknown/needs_attention` | 查看受保护的 `/api/admin/qq` 和 [A2 异常恢复边界](a2.md#未知发送的处理边界)，先核对，不批量重发 |
| 模型配置或生成失败 | 打开 `/models` 查看调用错误类别，检查供应商地址、Key 和模型名；状态页的 `configured` 只表示配置可用 |
| 检查配置格式和必填项 | `docker compose config --quiet`；已构建镜像后，可再运行 `docker compose run --rm --no-deps bot check-config` 检查 bot 设置 |

在目标 Linux 主机上，待容器空闲后运行 `docker stats --no-stream`，并记录宿主内存和磁盘：

```bash
free -m
df -h .
```

分别保留 NapCat 未登录和已登录的结果，并按总体方案 §12 的预算检查。

`docker compose stop` 停止服务，`docker compose up -d --wait` 恢复。保留数据库卷与 NapCat 卷；更新前备份，日常停止或重建时不加 `--volumes`。
