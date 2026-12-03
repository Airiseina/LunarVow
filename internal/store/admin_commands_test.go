package store

import (
	"reflect"
	"strings"
	"testing"

	"lunarvow/internal/qq"
)

func TestAdminCommandChineseAndEnglishAliases(t *testing.T) {
	for _, pair := range [][2]string{
		{"/帮助", "/help"}, {"/管理 帮助", "/bot help"}, {"/管理 状态", "/bot status"},
		{"/管理 停止", "/bot stop"}, {"/管理 停止 私聊 12345", "/bot stop dm 12345"}, {"/管理 停止 群 56789", "/bot stop group 56789"},
		{"/管理 好友 12345", "/bot relation 12345"}, {"/管理 好友 12345 70", "/bot relation 12345 70"},
		{"/管理 群 56789", "/bot group 56789"}, {"/管理 群 56789 85", "/bot group 56789 85"},
		{"/管理 待办 添加 删除 群 的记录", "/bot todo add 删除 群 的记录"}, {"/管理 待办 列表", "/bot todo list"}, {"/管理 待办 完成 8", "/bot todo done 8"},
		{"/管理 兴趣 添加 列表 群 游戏", "/bot interest add 列表 群 游戏"}, {"/管理 兴趣 删除 city walk", "/bot interest remove city walk"}, {"/管理 兴趣 列表", "/bot interest list"},
		{"/管理 触发 记忆", "/bot trigger memory"}, {"/管理 触发 群巡检", "/bot trigger group"}, {"/管理 触发 主动私聊", "/bot trigger dm"}, {"/管理 触发 主动私聊 12345", "/bot trigger dm 12345"}, {"/管理 触发 评判", "/bot trigger rsi"}, {"/管理 触发 表情巡视", "/bot trigger sticker_patrol"}, {"/管理 触发 简报", "/bot trigger briefing"},
		{"/管理 简报", "/bot briefing"}, {"/管理 简报 状态", "/bot briefing status"}, {"/管理 简报 开启", "/bot briefing on"}, {"/管理 简报 关闭", "/bot briefing off"}, {"/管理 简报 时间 21:30", "/bot briefing time 21:30"}, {"/管理 简报 条数 10", "/bot briefing limit 10"},
		{"/管理 简报 主题 添加 群 列表", "/bot briefing topic add 群 列表"}, {"/管理 简报 主题 删除 city walk", "/bot briefing topic remove city walk"}, {"/管理 简报 主题 列表", "/bot briefing topic list"},
		{"/管理 简报 目标 添加 私聊 12345", "/bot briefing target add dm 12345"}, {"/管理 简报 目标 删除 群 56789", "/bot briefing target remove group 56789"}, {"/管理 简报 目标 列表", "/bot briefing target list"},
		{"/bot 简报 target 添加 群 56789", "/bot briefing target add group 56789"}, {"/管理 trigger memory", "/bot trigger memory"},
	} {
		t.Run(pair[0], func(t *testing.T) {
			want := strings.Fields(pair[1])
			if pair[1] == "/help" {
				want = []string{"/bot", "help"}
			}
			for _, input := range pair {
				if got := parseAdminCommand(input); !reflect.DeepEqual(got, want) {
					t.Fatalf("%q: got %q, want %q", input, got, want)
				}
			}
		})
	}
	for _, verb := range []string{"刷屏", "辱骂", "恢复", "禁图", "开图", "禁主动", "开主动"} {
		got := parseAdminCommand("/管理 好友 12345 " + verb)
		if !reflect.DeepEqual(got, []string{"/bot", "relation", "12345", verb}) {
			t.Fatal("friend action changed", got)
		}
	}
	for _, verb := range []string{"恢复", "静默", "解除静默"} {
		got := parseAdminCommand("/管理 群 56789 " + verb)
		if !reflect.DeepEqual(got, []string{"/bot", "group", "56789", verb}) {
			t.Fatal("group action changed", got)
		}
	}
	for _, text := range []string{"", "你好，/管理 状态", "帮助", "管理 状态", "/管理", "/bot", "/帮助 更多", "/help more", "/管理员 状态", "/botany status"} {
		if got := parseAdminCommand(text); got != nil {
			t.Fatalf("ordinary text parsed as command: %q -> %q", text, got)
		}
	}
}

func TestAdminCommandsRequireNonAnonymousAdministratorDM(t *testing.T) {
	for _, tc := range []struct {
		name, kind, actor, admin string
		anonymous, want          bool
	}{
		{"administrator DM", "dm", "12345", "12345", false, true},
		{"ordinary friend", "dm", "23456", "12345", false, false},
		{"administrator group", "group", "12345", "12345", false, false},
		{"anonymous DM", "dm", "12345", "12345", true, false},
		{"administrator not configured", "dm", "12345", "", false, false},
		{"temporary session", "temp", "12345", "12345", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := qq.Message{Kind: tc.kind, Actor: tc.actor, Anonymous: tc.anonymous}
			for _, text := range []string{"/帮助", "/管理 状态", "/管理 简报 开启", "/help", "/bot status", "收藏表情: 开心"} {
				m.Text = text
				if got := isAdminDM(m, ChatIngress{AdminID: tc.admin}); got != tc.want {
					t.Fatalf("%q: admin gate got %t", text, got)
				}
			}
		})
	}
}

func TestStickerBookmarkAcceptsBothColons(t *testing.T) {
	for _, text := range []string{"收藏表情： 庆祝 群 | 添加 成功", "收藏表情: 庆祝 群 | 添加 成功"} {
		body, ok := stickerBookmarkText(text)
		if !ok || body != "庆祝 群 | 添加 成功" {
			t.Fatal(text, body, ok)
		}
	}
	if _, ok := stickerBookmarkText("请收藏表情: 开心"); ok {
		t.Fatal("ordinary sentence became a bookmark command")
	}
}

func TestAdminTriggerFriendlyNames(t *testing.T) {
	for kind, want := range map[string]string{"memory": "记忆整理", "group": "群聊巡检", "dm": "主动私聊", "rsi": "回复评判", "sticker_patrol": "表情巡视", "briefing": "热点简报"} {
		if got := adminTriggerName(kind); got != want {
			t.Fatalf("%s: %s", kind, got)
		}
	}
}
