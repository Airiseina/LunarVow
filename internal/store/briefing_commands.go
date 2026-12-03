package store

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/briefing"
)

const briefingHelp = "/管理 简报 [状态|开启|关闭|时间 HH:MM|条数 3–30]\n/管理 简报 主题 添加|删除|列表 [主题]\n/管理 简报 目标 添加|删除|列表 [私聊|群 ID]\n/管理 触发 简报"

func (s *QQStore) adminBriefing(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string, w []string) error {
	reply := func(text string) error { return s.participationReply(ctx, tx, m, event, thread, text) }
	if _, e := tx.Exec(ctx, `SELECT singleton FROM briefing_config FOR UPDATE`); e != nil {
		return e
	}
	c, e := readBriefingConfig(ctx, tx)
	if e != nil {
		return e
	}
	args := w[2:]
	if len(args) == 0 {
		args = []string{"status"}
	}
	if len(args) == 1 && args[0] == "status" {
		var sources, targets int
		var latest string
		e = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM briefing_sources WHERE enabled),(SELECT count(*) FROM briefing_recipients WHERE source_id=$1 AND enabled),coalesce((SELECT state||' / '||item_count||'条 / '||error FROM briefing_runs WHERE source_id=$1 ORDER BY id DESC LIMIT 1),'尚未运行')`, s.SourceID).Scan(&sources, &targets, &latest)
		if e != nil {
			return e
		}
		return reply(fmt.Sprintf("每日简报：%t，北京时间 %s，最多 %d 条；主题 %d 个，启用信源 %d 个，额外目标 %d 个。管理员 %s 为必选目标。最近：%s", c.Enabled, c.PushTimeBJ, c.MaxItems, len(c.Topics), sources, targets, s.AdminID, latest))
	}
	if len(args) >= 2 && args[0] == "target" {
		if len(args) == 2 && args[1] == "list" {
			var list string
			e = tx.QueryRow(ctx, `SELECT coalesce(string_agg(kind||' '||target_id||CASE WHEN enabled THEN ' ✓' ELSE '（停用）' END,E'\n' ORDER BY id),'暂无额外目标') FROM briefing_recipients WHERE source_id=$1`, s.SourceID).Scan(&list)
			if e != nil {
				return e
			}
			return reply("管理员 " + s.AdminID + "（必选）\n" + list)
		}
		if len(args) != 4 || (args[1] != "add" && args[1] != "remove") || (args[2] != "dm" && args[2] != "group") || !qq.ID(args[3]).Positive() {
			return reply(briefingHelp)
		}
		id, _ := strconv.ParseInt(args[3], 10, 64)
		args[3] = strconv.FormatInt(id, 10)
		if args[1] == "add" {
			e = saveBriefingRecipient(ctx, tx, s.SourceID, briefing.Recipient{Kind: args[2], TargetID: args[3], Enabled: true})
		} else {
			_, e = tx.Exec(ctx, `DELETE FROM briefing_recipients WHERE source_id=$1 AND kind=$2 AND target_id=$3`, s.SourceID, args[2], args[3])
		}
		if e != nil {
			return e
		}
		if e = briefingAudit(ctx, tx, m.Actor, "recipient", args[3]); e != nil {
			return e
		}
		return reply("已更新额外简报目标；管理员始终保留。")
	}
	switch {
	case len(args) == 1 && (args[0] == "on" || args[0] == "off"):
		c.Enabled = args[0] == "on"
		if !c.Enabled {
			c.Mode = "off"
		} else if c.Mode == "off" {
			c.Mode = "cloud_fallback"
		}
	case len(args) == 2 && args[0] == "time":
		c.PushTimeBJ = args[1]
	case len(args) == 2 && args[0] == "limit":
		c.MaxItems, _ = strconv.Atoi(args[1])
	case len(args) >= 2 && args[0] == "topic":
		if len(args) == 2 && args[1] == "list" {
			return reply("关注主题：" + strings.Join(c.Topics, "、"))
		}
		if len(args) < 3 || (args[1] != "add" && args[1] != "remove") {
			return reply(briefingHelp)
		}
		topic := strings.Join(args[2:], " ")
		if args[1] == "add" {
			if !slices.Contains(c.Topics, topic) {
				c.Topics = append(c.Topics, topic)
			}
		} else {
			c.Topics = slices.DeleteFunc(c.Topics, func(s string) bool { return s == topic })
		}
	default:
		return reply(briefingHelp)
	}
	if err := c.Validate(); err != nil {
		return reply(err.Error())
	}
	if e = saveBriefingConfig(ctx, tx, c); e != nil {
		return e
	}
	if e = briefingAudit(ctx, tx, m.Actor, "config", s.SourceID); e != nil {
		return e
	}
	return reply("简报配置已立即生效。")
}
