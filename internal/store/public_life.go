package store

import (
	"context"
	"strings"
	"time"
)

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
