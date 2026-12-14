package store

import (
	"context"
	"fmt"
	"lunarvow/internal/qq"
	"strings"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/model"
)

func (s *QQStore) buildStatusBar(ctx context.Context, t *Turn, session *model.ChatContext, hot historyWindow) (string, error) {
	now := time.Now()
	var last *time.Time
	var rounds, actors, messages int
	var pending bool
	err := s.Pool.QueryRow(ctx, `SELECT
 (SELECT max(received_at) FROM events WHERE source_id=$1 AND thread_id=$2 AND kind='qq_message' AND seq<$3),
 (SELECT count(*) FROM turns tr JOIN events e ON e.id=tr.input_event_id WHERE tr.thread_id=$2 AND tr.status='completed' AND e.received_at>=date_trunc('day',now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'),
 (SELECT count(DISTINCT e.actor_id) FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.thread_id=$2 AND e.received_at>=now()-interval '10 minutes' AND NOT q.anonymous),
 (SELECT count(*) FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.thread_id=$2 AND e.received_at>=now()-interval '10 minutes' AND NOT q.anonymous),
 EXISTS(SELECT FROM tickets WHERE source_id=$1 AND thread_id=$2 AND requester=$4 AND workflow='chat.lookup.v1' AND state IN ('queued','running') AND deadline_at>now())`, s.SourceID, t.Thread, t.Watermark, t.Message.Actor).Scan(&last, &rounds, &actors, &messages, &pending)
	if err != nil {
		return "", err
	}
	relation := "初识"
	score := session.ActorScore
	if session.Group {
		score = min(score, session.Score)
		if !session.ActorFriend {
			score = 5
		}
	}
	if score >= 80 {
		relation = "很铁的熟人"
	} else if score >= 60 {
		relation = "熟络好友"
	}
	name := t.Message.DisplayName
	if name == "" {
		name = hot.triggerSpeaker
	}
	if name == "" {
		name = "对方"
	}
	scene := fmt.Sprintf("场景：私聊 · %s · %s", name, relation)
	if isPokeMessage(t.Message) {
		scene += " · 被戳一戳"
	}
	if session.Group {
		trigger := "被 @"
		if t.Proactive {
			trigger = "群巡检主动旁听"
		} else if t.Message.ReplyID != "" {
			trigger = "引用接话"
		}
		social, e := loadSocialContext(ctx, s.Pool, s.SourceID, t.Thread, s.Account, []string{t.Event}, t.GroupNames)
		if e != nil {
			return "", e
		}
		c := social[t.Event]
		if !t.Proactive && c.QuoteBot {
			atBot := false
			for _, seg := range c.Segments {
				atBot = atBot || seg.Type == "at" && qq.NormalizeMention(seg.Data["qq"]) == s.Account
			}
			if !atBot {
				trigger = "引用回复你"
			}
		}
		if c.Speaker != "" {
			name = c.Speaker
		}
		if isPokeMessage(t.Message) {
			trigger = "被戳一戳"
		}
		scene = fmt.Sprintf("场景：群聊 · 近10分钟 %d 人 / %d 条 · %s\n当前发言人：%s（%s） · 指向：%s\n你的身份：%s", actors, messages, trigger, name, relation, socialDirection(c), botName(c.Names, s.Account))
	}
	lines := []string{chatClock(now), scene, fmt.Sprintf("节奏：今日已聊 %d 轮", rounds)}
	if last != nil {
		lines[2] += " · " + conversationGap(now.Sub(*last))
	}
	if moodLine := s.currentMoodLine(ctx, now); moodLine != "" {
		lines = append(lines, moodLine)
	}
	if !session.Group && score >= 60 {
		var followup string
		err = s.Pool.QueryRow(ctx, `SELECT coalesce((SELECT topic||'：'||context_summary FROM proactive_followups f WHERE source_id=$1 AND actor_id=$2 AND state='pending' AND expires_at>now() AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=f.source_event_id) ORDER BY due_after LIMIT 1),'')`, s.SourceID, t.Message.Actor).Scan(&followup)
		if err != nil {
			return "", err
		}
		if followup != "" {
			lines = append(lines, "近期挂念："+memory.Bound(followup, 180))
		}
	}
	if pending {
		lines = append(lines, "当前任务：本会话的联网查询正在处理")
	}
	var interests string
	if err = s.Pool.QueryRow(ctx, `SELECT coalesce(string_agg(label,'、'),'') FROM (SELECT label FROM qq_interests WHERE source_id=$1 AND active ORDER BY revision DESC,label LIMIT 3) x`, s.SourceID).Scan(&interests); err != nil {
		return "", err
	}
	if interests != "" {
		lines = append(lines, "已发布的兴趣："+interests)
	}
	return strings.Join(lines, "\n"), nil
}
func conversationGap(gap time.Duration) string {
	if gap < time.Minute {
		return fmt.Sprintf("刚聊完 %d 秒前", max(0, int(gap.Seconds())))
	}
	if gap >= 24*time.Hour {
		return fmt.Sprintf("距上次对话 %d 天", int(gap.Hours()/24))
	}
	if gap < time.Hour {
		return fmt.Sprintf("间隔 %d 分钟", int(gap.Minutes()))
	}
	return fmt.Sprintf("间隔 %d 小时 %d 分钟", int(gap.Hours()), int(gap.Minutes())%60)
}
func historyTimeAnchor(at, now time.Time) string {
	return fmt.Sprintf("--- %s（%s）---", at.In(beijing).Format("2006-01-02 15:04"), relativeAge(now.Sub(at)))
}
func historyTimeGapAnchor(previous, current, now time.Time) string {
	gap := current.Sub(previous)
	if gap >= 5*time.Minute {
		return fmt.Sprintf("--- %s（距上一条%s · %s）---", current.In(beijing).Format("2006-01-02 15:04"), relativeGap(gap), relativeAge(now.Sub(current)))
	}
	return historyTimeAnchor(current, now)
}
func relativeGap(gap time.Duration) string {
	if gap < time.Minute {
		return fmt.Sprintf(" %d 秒", max(0, int(gap.Seconds())))
	}
	if gap >= 24*time.Hour {
		return fmt.Sprintf(" %d 天", int(gap.Hours()/24))
	}
	if gap < time.Hour {
		return fmt.Sprintf(" %d 分钟", int(gap.Minutes()))
	}
	if mins := int(gap.Minutes()) % 60; mins > 0 {
		return fmt.Sprintf(" %d 小时 %d 分钟", int(gap.Hours()), mins)
	}
	return fmt.Sprintf(" %d 小时", int(gap.Hours()))
}
func relativeAge(age time.Duration) string {
	if age < time.Minute {
		return "刚才"
	}
	if age < time.Hour {
		return fmt.Sprintf("%d分钟前", int(age.Minutes()))
	}
	if age < 24*time.Hour {
		if mins := int(age.Minutes()) % 60; mins >= 15 {
			return fmt.Sprintf("%d小时%d分钟前", int(age.Hours()), mins)
		}
		return fmt.Sprintf("%d小时前", int(age.Hours()))
	}
	return fmt.Sprintf("%d天前", int(age.Hours()/24))
}
