package store

import (
	"strings"

	"lunarvow/internal/qq"
)

const adminHelp = `管理员命令（仅本人私聊）：
/帮助 或 /管理 帮助
/管理 状态
/管理 停止 [私聊|群 QQ号或群号]
/管理 好友 QQ号 [分数|刷屏|辱骂|恢复|禁图|开图|禁主动|开主动]
/管理 群 群号 [分数|恢复|静默|解除静默]
/管理 待办 添加 内容／列表／完成 编号
/管理 兴趣 添加 兴趣名／列表／删除 兴趣名
/管理 触发 记忆|群巡检|主动私聊|评判|表情巡视|简报 [主动私聊可选好友QQ]
/管理 简报 [状态|开启|关闭|时间 HH:MM|条数 N|主题|目标]
引用图片后发送 收藏表情：标签1 标签2 | 可选描述
兼容原 /bot ... 与 /help 英文命令。`

func isAdminDM(m qq.Message, in ChatIngress) bool {
	return m.Kind == "dm" && !m.Anonymous && in.AdminID != "" && m.Actor == in.AdminID
}

// Normalize only command positions. User-provided bodies, labels and topics are
// left untouched, including words which also happen to be command aliases.
func parseAdminCommand(text string) []string {
	words := strings.Fields(text)
	if len(words) == 1 && (words[0] == "/帮助" || words[0] == "/help") {
		return []string{"/bot", "help"}
	}
	if len(words) < 2 || (words[0] != "/管理" && words[0] != "/bot") {
		return nil
	}
	words[0] = "/bot"
	alias := func(index int, names map[string]string) {
		if index < len(words) {
			if value, ok := names[words[index]]; ok {
				words[index] = value
			}
		}
	}
	alias(1, map[string]string{"帮助": "help", "状态": "status", "停止": "stop", "好友": "relation", "群": "group", "待办": "todo", "兴趣": "interest", "触发": "trigger", "简报": "briefing"})
	kinds := map[string]string{"私聊": "dm", "群": "group"}
	switch words[1] {
	case "stop":
		alias(2, kinds)
	case "todo":
		alias(2, map[string]string{"添加": "add", "列表": "list", "完成": "done"})
	case "interest":
		alias(2, map[string]string{"添加": "add", "列表": "list", "删除": "remove"})
	case "trigger":
		alias(2, map[string]string{"记忆": "memory", "群巡检": "group", "主动私聊": "dm", "评判": "rsi", "表情巡视": "sticker_patrol", "简报": "briefing"})
	case "briefing":
		alias(2, map[string]string{"状态": "status", "开启": "on", "关闭": "off", "时间": "time", "条数": "limit", "主题": "topic", "目标": "target"})
		if len(words) > 2 && (words[2] == "topic" || words[2] == "target") {
			alias(3, map[string]string{"添加": "add", "删除": "remove", "列表": "list"})
			if words[2] == "target" {
				alias(4, kinds)
			}
		}
	}
	return words
}

func stickerBookmarkText(text string) (string, bool) {
	for _, prefix := range []string{"收藏表情：", "收藏表情:"} {
		if strings.HasPrefix(text, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(text, prefix)), true
		}
	}
	return "", false
}
