# QQ 富媒体能力矩阵 · A2

状态日期：2026-11-09。NapCat 部署镜像固定为 `v4.18.42`，**尚未登录真实专用 QQ 实测**。镜像标签不等于已验证该账号全部协议能力。

| 类型 | 本地字段解析 | 原消息/文件取回 | 真实 QQ 回发 | A6 可自动发送 |
| --- | --- | --- | --- | --- |
| 普通图片 `image` | 已用合成样例验证 file/url/sub_type/type | 待实测；不能将临时 URL 当长期文件 | 待实测；图文数组仅通过模拟 OneBot 账本测试 | 否 |
| 内置表情 `face` | 已验证 id | 通常无需下载；具体可复用 ID 待实测 | 待实测 | 否 |
| 商城表情 `mface` 或实现特有格式 | 已验证 mface 字段投影；真实格式待录制 | 待实测；失败须跳过 | 待实测 | 否 |
| GIF/动图 | 仅验证 image 包含 GIF 文件名的样例；不凭后缀断言是动图 | 待验证真实字节、帧数与大小限制 | 待实测 | 否 |
| 引用 `reply` | 已验证原消息 ID，包括负 ID | 待验证 `get_msg` 能否找到已准入原消息及原图 | 未用于自动回发 | 否 |
| 文字 + 图片数组 | 已验证走同一 Action/outbox/模拟回执/锚点 | 不涉及真实文件 | 待实测 | 否 |

## 导出脱敏消息段

按 [A2 接入](a2.md#接入专用-qq)配置根目录 `.env` 中的 `LUNARVOW_QQ_WEBSOCKET_URL`、`LUNARVOW_QQ_ACCOUNT_ID` 和 `LUNARVOW_QQ_TOKEN` 后执行：

```bash
mkdir -p reports
docker compose run --rm --no-deps bot qq-inspect > reports/qq-media-shapes.jsonl
```

命令最长运行 2 分钟，也可 Ctrl+C。它只读，不发消息、不下载、不写入业务库；可与 bot 并行，且仅导出好友私聊、真实 @ 群消息及隔离临时会话的结构。建议使用专门的测试好友私聊，依次发送图片、内置表情、商城表情、GIF，再引用它们。

导出中正文、账号、群号、URL、文件标识、商城 key 和引用 ID 都被替换；内置 face 的公共数值 ID 可保留。首个能力记录只含版本白名单字段和 `can_send_image` 的声明。**声明为 true 也不会标记 send_verified**。合成样例见 [qq-media.synthetic.json](fixtures/qq-media.synthetic.json)，不能当作真实平台证据。

末尾的 `inspection_end.account_verified` 表示本次是否完成账号校验；始终未连通或输出失败时命令退出非零。没有样例输出不能视为对应媒体类型不可用。

## 专用账号后续验收记录

每次实测记录日期、NapCat 实际 `get_version_info`、部署镜像、接收形态、可取回、实际发送回执和限制。引用原图时只允许读取已经准入且作用域匹配的原事件，不借引用补拉被过滤的群正文。

发送验收应在受控测试会话经 Action/outbox 使用固定候选，验证文本+图片单包回执、原图引用、内置 face、商城表情失败降级和 GIF 限额；A2 尚未提供任意 URL 或 QQ 文件标识的公开发送入口。此项需要专用账号及真实文件，当前保留为联调待办。

未完成取回、来源与回发验证的类型保持禁用；A6 不得仅凭 `image`、CDN URL 或库的 API 声明自动开放。
