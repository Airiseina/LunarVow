package store

import (
	"context"
	"strings"
	"time"

	"lunarvow/internal/memory"
)

func mentionsBotProfile(texts ...string) bool {
	for _, text := range texts {
		text = strings.ToLower(text)
		for _, term := range []string{"空间", "说说", "动态", "签名", "个签", "头像", "在线状态", "资料", "网名", "昵称", "简介",
			"qzone", "qq zone", "profile", "avatar", "signature", "online status", "nickname", "your bio"} {
			if strings.Contains(text, term) {
				return true
			}
		}
	}
	return false
}

const publicProfileHistorySQL = `SELECT action,done_at,payload_summary,coalesce(CASE action
 WHEN 'send_qzone_msg' THEN payload->>'content'
 WHEN 'set_self_longnick' THEN payload->>'longNick'
 WHEN 'set_diy_online_status' THEN payload->>'wording'
 WHEN 'set_qq_profile' THEN payload->>'nickname'
 WHEN 'set_qzone_profile' THEN concat_ws('，',payload->>'name',payload->>'description')
 END,'') FROM (
 SELECT action,done_at,id,payload_summary,payload,
 row_number() OVER(PARTITION BY action ORDER BY done_at DESC,id DESC) n
 FROM bot_profile_actions a WHERE source_id=$1 AND state='done' AND ` + publicProfileAction + `
 AND action IN ('send_qzone_msg','set_self_longnick','set_diy_online_status','set_qq_avatar','set_qq_profile','set_qzone_profile')
 ) h WHERE n<=CASE action WHEN 'send_qzone_msg' THEN 5 WHEN 'set_self_longnick' THEN 2 ELSE 1 END
 ORDER BY done_at DESC,id DESC`

func profileHistoryLine(at time.Time, action, summary, content string) string {
	label := ""
	content = strings.TrimSpace(content)
	switch action {
	case "send_qzone_msg":
		label = "说说"
		if content == "" {
			content = "发了一条配图/表情包说说"
		}
	case "set_self_longnick":
		label = "个签"
	case "set_diy_online_status":
		label = "在线状态"
	case "set_qq_avatar":
		label = "头像"
		content = strings.TrimSpace(summary)
		if content == "" || strings.HasPrefix(content, action+" ") || strings.HasPrefix(content, "{") || strings.Contains(content, "base64") {
			content = "换了新头像"
		}
	case "set_qq_profile":
		label = "昵称"
	case "set_qzone_profile":
		label = "空间资料"
	}
	return at.In(beijing).Format("01-02 15:04") + " " + label + "：" + content
}

func (s *QQStore) recentPublicProfileContext(ctx context.Context) (string, error) {
	rows, err := s.Pool.Query(ctx, publicProfileHistorySQL, s.SourceID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var action, summary, content string
		var at time.Time
		if err := rows.Scan(&action, &at, &summary, &content); err != nil {
			return "", err
		}
		lines = append(lines, profileHistoryLine(at, action, summary, content))
	}
	if err := rows.Err(); err != nil || len(lines) == 0 {
		return "", err
	}
	var body strings.Builder
	body.WriteString("以下是你自己近期公开的QQ空间说说与资料记录（仅当对方在问你自己的说说、个签、头像或状态时可自然回应；绝不主动提起，也不要把别人发的动态当成你的）：")
	// Reserve space for older entries even when the newest post is long.
	for i, line := range lines {
		body.WriteByte('\n')
		body.WriteString(memory.Bound(line, (1200-body.Len())/(len(lines)-i)))
	}
	return body.String(), nil
}

// Public action receipts are the only source of profile continuity; no private chat is read.
func (s *QQStore) publicLifeState(ctx context.Context, now time.Time) string {
	parts := []string{s.currentMoodLine(ctx, now)}
	if activity := s.publicLifeActivity(ctx); activity != "" {
		parts = append(parts, activity)
	}
	return strings.Join(parts, "\n")
}

func (s *QQStore) publicLifeActivity(ctx context.Context) string {
	var parts []string
	rows, err := s.Pool.Query(ctx, `SELECT action,left(summary,250),done_at FROM (
 SELECT action,CASE action WHEN 'send_qzone_msg' THEN payload->>'content'
 WHEN 'like_qzone' THEN '赞了好友的动态' WHEN 'comment_qzone' THEN '评论了好友的动态'
 ELSE payload_summary END AS summary,done_at,row_number() OVER(PARTITION BY action ORDER BY done_at DESC,id DESC) n
 FROM bot_profile_actions a WHERE source_id=$1 AND state='done' AND done_at>=now()-interval '24 hours'
 AND `+publicProfileAction+`
 AND action IN ('set_qq_avatar','set_self_longnick','send_qzone_msg','like_qzone','comment_qzone')) h WHERE n=1 ORDER BY done_at DESC LIMIT 5`, s.SourceID)
	if err != nil {
		return strings.Join(parts, "\n")
	}
	defer rows.Close()
	for rows.Next() {
		var action, summary string
		var at time.Time
		if rows.Scan(&action, &summary, &at) != nil {
			break
		}
		parts = append(parts, at.In(beijing).Format("01-02 15:04")+" 已完成 "+action+"："+summary)
	}
	return strings.Join(parts, "\n")
}
