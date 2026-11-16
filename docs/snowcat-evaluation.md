# SnowCatQQ 源码评估

评估日期：2026-11-12。对照 [SnowCatQQ 固定提交 4bd67e3](https://github.com/DandanLLab/SnowCatQQ/tree/4bd67e3c9b54df5baa12dacd5f49850bf70157fb) 与 LunarVow A2 的现有 Compose、WebSocket 客户端和出站账本。

## 结论

SnowCat 值得作为可维护的 QQ 网关候选。它含有 Linux Shell/Framework 路径和原生模块，可以尝试做成单独的 Linux 镜像。当前仓库没有可直接构建的 Dockerfile，公开首发也没有给出该 Linux 组合的运行验证。把 TypeScript 编译成产物、将产物做成镜像、让镜像在某个 QQ 版本上登录并收发，是三道独立的验收关。

## 构建和升级证据

| 检查项 | 源码证据 | 对 LunarVow 的影响 |
| --- | --- | --- |
| 应用层可编译 | 根清单有 WebUI、Shell、Framework、内置插件的构建任务；Shell 的 Vite 配置生成 `napcat.mjs`，并复制 WebUI、配置、加载器和原生文件。另有 pnpm 锁文件。 [根清单](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/package.json) · [Shell 打包](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-shell/vite.config.ts) | 可以控制 TS 和 OneBot 层的修改与重建。打包还会复制已编译的原生文件，并不会从源码重编它们。 |
| CI 有改名残留 | Ubuntu CI 声明 Node 20 / pnpm 9，但 WebUI/插件过滤仍是 `napcat-*`，Shell/Framework 的产物路径仍是 `packages/napcat-*/dist`，实际包名和目录为 `snowcat-*`。 [CI](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/.github/workflows/build-ci.yml) · [WebUI 包清单](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-webui-frontend/package.json) | 自建流程先修正包选择、产物路径，显式验证 bundle 和静态资源都已生成。Ubuntu runner 只说明构建目标，不能证明 Linux QQ 登录可用。 |
| Linux 运行路径 | Shell 基础入口识别 Linux，并加载本地 QQ 的 `wrapper.node`，之后初始化登录服务；原生加载器识别 Linux x64/arm64，仓库有相应的预编译文件。 [Shell 基础入口](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-shell/base.ts) · [原生加载器](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-core/packet/handler/napi2nativeLoader.ts) | Linux 不是空白，但必须另备对应的 QQ 安装包和可运行的加载环境，验证它们与镜像架构及系统库匹配。Windows 首发验证不能覆盖这一点。 |
| 容器组装缺失 | 完整 Git 文件树无 Dockerfile。下游工作流通过外部仓库及其权限触发 Docker/AppImage/NodeLoader 发布。当前 LunarVow Compose 沿用 NapCat 镜像自己的入口和卷路径。 [下游工作流](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/.github/workflows/release-downstream.yml) · [Compose](../docker-compose.yml) | 单独维护 Linux 镜像和 Compose 覆盖文件，逐项验证启动入口、容器内服务端口、状态、信号退出和卷挂载。不能只替换 `image:`。 |
| QQ 升级受版本约束 | QQ 提供的 `wrapper.node` 与 SnowCat 的 TS 不同源；`MoeHoo`、`napi2native` 等在仓库里以预编译模块提供，完整文件树未找到它们的 Linux 编译工程。Packet 层按 QQ 完整版本和架构查表，找不到时有明确失败分支。 [原生文件](https://github.com/DandanLLab/SnowCatQQ/tree/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-native) · [版本选择](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-core/packet/handler/client.ts#L197) | 有 TS 源码可以修 OneBot、消息映射、WebUI、构建，不能保证独立修复任意新 QQ 的原生兼容问题。Packet 分支失败也不能直接推断普通文本一定不可用，需分别验收。 |

## 最小迁移边界

- LunarVow 保持 OneBot 11 适配层。源码已确认 SnowCat 的综合正向 WebSocket、Bearer、数组格式、`echo`、群聊与私聊发送及 `message_id`；新网关通过后，业务侧主要切换网关地址和凭据。 [正向 WS](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-onebot/network/websocket-server.ts) · [消息发送](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-onebot/action/msg/SendMsg.ts)
- 回执分类是切换前的明确改动：SnowCat 的 WS 动作捕获异常返回 `failed/1200`，无法说明调用是否已产生外部效果。LunarVow 当前对非零失败码统一记 `not_sent`；试接前应只将能证明未发送的结果记为 `not_sent`，其余保守进入 `unknown`。 [SnowCat 回执实现](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/packages/snowcat-onebot/action/OneBotAction.ts#L104) · [LunarVow 回执分类](../internal/onebot/client.go#L29)
- 第一轮只验证专用账号登录、真实群 @、好友私聊、消息 ID 回执和断线后不重发。富媒体另按 [能力矩阵](qq-media-capabilities.md) 测试。无需引入 MCP 或扩展动作。
- 真机通过后保存兼容组合：SnowCat commit、Linux QQ 版本、镜像架构及摘要、原生文件校验值、依赖锁和测试记录。QQ、网关和镜像分开升级，验证通过再切换。 [仓库许可证](https://github.com/DandanLLab/SnowCatQQ/blob/4bd67e3c9b54df5baa12dacd5f49850bf70157fb/LICENSE) 含使用、修改与再分发限制；公开分发镜像前应确认许可范围。

## 本轮验证边界

已读取固定提交的完整 Git 文件索引，并在项目的 `.cache/snowcat-review/` 保存构建、Linux 启动和 OneBot 的关键源文件。Git 直连被重置，完整 ZIP 下载超时，保留为 `.zip.partial`，不能当作完整备份。未安装上游依赖、运行上游启动脚本、构建镜像或登录 QQ；LunarVow 的生产 Compose 未更改。
