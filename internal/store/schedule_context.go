package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

// Scheduled tasks carry their own intent and never relabel an old user message as a new request.
func (s *QQStore) scheduledContext(ctx context.Context, t *Turn) ([]model.Message, error) {
	c := &model.ChatContext{EventID: t.Event, EventKind: t.EventKind, Proactive: true, Group: t.Message.Kind == "group"}
	err := s.Pool.QueryRow(ctx, `SELECT coalesce((SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2),5),coalesce((SELECT score FROM qq_group_activity WHERE thread_id=$3),5),coalesce((SELECT sender_is_friend FROM qq_messages q JOIN events e ON e.id=q.event_id WHERE e.source_id=$1 AND e.actor_id=$2 ORDER BY e.received_at DESC,e.seq DESC LIMIT 1),false)`, s.SourceID, t.Message.Actor, t.Thread).Scan(&c.ActorScore, &c.Score, &c.ActorFriend)
	if err != nil {
		return nil, err
	}
	if !c.Group {
		c.Score = c.ActorScore
	}
	scheduledRelationship(c, t, s.Account)
	c.ProactivePrompt = prompt.ProactiveGroupOpen
	switch t.ScheduleKind {
	case "reminder":
		c.ProactivePrompt = prompt.ScheduleReminder
	case "festival":
		c.ProactivePrompt = prompt.FestivalGreeting
	case "birthday":
		c.ProactivePrompt = prompt.BirthdayGreeting
	case "external_event", "self_timer":
		c.ProactivePrompt = prompt.ExternalEventShare
	}
	c.FewShot = s.loadFewShotContext(ctx, c.Group, t.Thread, t.ScheduleSummary)
	c.Expressions = s.loadExpressionsContext(ctx, c.Group, t.Thread, t.ScheduleSummary)
	if t.SendMedia {
		c.StickerHint, err = s.stickerHint(ctx, t)
		if err != nil {
			return nil, err
		}
	}
	now := time.Now()
	runtimeState := "北京时间：" + now.In(beijing).Format(time.RFC3339) + "\n本次约定或由头：" + t.ScheduleSummary
	var angle, city string
	var feedID *int64
	if t.EventKind == "qq_group_open" {
		err = s.Pool.QueryRow(ctx, `SELECT coalesce(e.open_angle,''),e.open_feed_id,coalesce(nullif(btrim(g.weather_city),''),$2) FROM events e JOIN qq_group_activity g ON g.thread_id=e.thread_id WHERE e.id=$1`, t.Event, s.WeatherCity).Scan(&angle, &feedID, &city)
		if err != nil {
			return nil, err
		}
		runtimeState += "\n" + s.groupOpeningState(ctx, angle, city, now, s.currentMoodLine(ctx, now))
	} else {
		runtimeState += "\n" + s.currentMoodLine(ctx, now)
	}
	input := []model.Message{{Kind: "settings", Context: c}, model.RuntimeMessage(runtimeState)}
	if t.EventKind == "qq_group_open" || t.ScheduleKind == "external_event" || t.ScheduleKind == "self_timer" {
		note, err := s.openingHistory(ctx, t.Thread, false)
		if err != nil {
			return nil, err
		}
		if note != "" {
			input = append(input, model.Message{Role: "user", Kind: "context", Text: prompt.Background("turn_state", "history", "untrusted", note)})
		}
	}
	if t.EventKind == "qq_group_open" {
		background, err := s.scheduledGroupBackground(ctx, t)
		if err != nil {
			return nil, err
		}
		if background != "" {
			input = append(input, model.Message{Role: "user", Kind: "context", Text: prompt.Background("group_ambient", "group_recent", "untrusted", background)})
		}
	}

	if t.EventKind == "qq_group_open" && angle != "life_feed" {
		feedID = nil
	}
	if t.ScheduleKind == "external_event" || t.ScheduleKind == "self_timer" {
		err = s.Pool.QueryRow(ctx, `SELECT feed_id FROM bot_schedules WHERE source_id=$1 AND fired_event_id=$2`, s.SourceID, t.Event).Scan(&feedID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	if feedID != nil {
		var title, link, summary, impression, bvid, aid, pic string
		err = s.Pool.QueryRow(ctx, `SELECT title,url,summary,impression,video_bvid,video_aid,coalesce(raw_meta->>'pic_url','') FROM bot_life_feeds WHERE source_id=$1 AND id=$2 AND state='ready'`, s.SourceID, *feedID).Scan(&title, &link, &summary, &impression, &bvid, &aid, &pic)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			if bvid != "" || aid != "" {
				t.ScheduledVideo = scheduledVideoCard(title, link, bvid, aid)
				t.ScheduledVideo.PicURL = pic
				link = t.ScheduledVideo.URL
			}
			input = append(input, model.Message{Role: "user", Kind: "context", Text: prompt.Background("life_feed", "bot_public", "untrusted", lifeFeedContext(title, link, summary, impression, t.ScheduledVideo != nil))})
		}
	}
	if angle == "group_care" {
		var topic string
		e := s.Pool.QueryRow(ctx, `SELECT fact_key||'：'||full_body `+freshGroupCare+` AND m.id=(SELECT open_memory_id FROM events WHERE id=$3)`, s.SourceID, t.Thread, t.Event).Scan(&topic)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil, nil
		}
		if e != nil {
			return nil, e
		}
		input = append(input, model.Message{Role: "user", Kind: "context", Text: prompt.Background("group_public_topics", "group_recent", "untrusted", topic)})
	}

	return input, nil
}

func scheduledVideoCard(title, link, bvid, aid string) *qq.VideoCard {
	v := &qq.VideoCard{Platform: "bilibili", Title: title, BVID: bvid, AID: aid}
	id := bvid
	if id == "" {
		id = "av" + aid
	}
	v.URL = "https://www.bilibili.com/video/" + id
	for _, ref := range qq.ExtractBilibiliVideoRefs(qq.Message{Text: link}) {
		if ref.BVID != "" && ref.BVID == bvid || ref.AID != "" && ref.AID == aid {
			v.Page = ref.Page
			if v.Page > 1 {
				v.URL += "?p=" + strconv.FormatInt(v.Page, 10)
			}
			break
		}
	}
	return v
}

func (s *QQStore) groupOpeningState(ctx context.Context, angle, city string, now time.Time, mood string) string {
	timing := ""
	if angle == "weather_time" {
		timing = s.Weather.Context(ctx, city, now)
	}
	parts := []string{"本次开场角度：" + angle, mood, timing}
	return strings.Join(parts, "\n")
}

// Read only this group's public trajectory; no personal memory retrieval is involved.
func (s *QQStore) scheduledGroupBackground(ctx context.Context, t *Turn) (string, error) {
	rows, err := s.Pool.Query(ctx, `WITH entries AS (
 SELECT e.id::text AS entry_id,e.received_at AS sent_at,e.seq,0 AS position,
 coalesce(nullif(q.sender_name,''),'群友·'||right(e.actor_id,4)) AS speaker,
 left(coalesce(c.text_body,q.text_body),300) AS body
 FROM events e JOIN threads th ON th.id=e.thread_id AND th.kind='group'
 JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=$2 AND e.kind='qq_message' AND e.seq<$3 AND e.received_at>=now()-interval '24 hours' AND NOT q.anonymous AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0)
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 UNION ALL
 SELECT a.id::text,coalesce(anchor.created_at,o.created_at),tr.input_watermark,1,'机器人',
 left((SELECT string_agg(seg#>>'{data,text}','' ORDER BY idx)
 FROM jsonb_array_elements(coalesce(c.segments,o.payload->'message','[]'::jsonb)) WITH ORDINALITY part(seg,idx)
 WHERE seg->>'type'='text'),300)
 FROM turns tr JOIN threads th ON th.id=tr.thread_id AND th.kind='group'
 JOIN events e ON e.id=tr.input_event_id JOIN actions a ON a.turn_id=tr.id
 JOIN outbox o ON o.action_id=a.id LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
 LEFT JOIN message_anchors anchor ON anchor.source_id=e.source_id AND anchor.thread_id=e.thread_id AND anchor.platform_message_id=o.platform_message_id
 WHERE e.source_id=$1 AND tr.thread_id=$2 AND tr.input_watermark<$3 AND o.status='confirmed' AND coalesce(anchor.created_at,o.created_at)>=now()-interval '24 hours'
 AND NOT EXISTS(SELECT FROM events hidden JOIN memory_hidden_events h ON h.event_id=hidden.id
 WHERE hidden.thread_id=tr.thread_id AND hidden.seq BETWEEN e.seq AND tr.input_watermark)
 ), recent AS (
 SELECT * FROM entries WHERE position=0 OR btrim(coalesce(body,''))<>''
 ORDER BY sent_at DESC,seq DESC,position DESC,entry_id DESC LIMIT 6
 ) SELECT sent_at,speaker,coalesce(body,''),entry_id FROM recent ORDER BY sent_at,seq,position,entry_id`, s.SourceID, t.Thread, t.Watermark)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var lines []string
	type entry struct {
		sent              time.Time
		speaker, body, id string
	}
	var entries []entry
	var ids []string
	for rows.Next() {
		var e entry
		if err = rows.Scan(&e.sent, &e.speaker, &e.body, &e.id); err != nil {
			return "", err
		}
		entries = append(entries, e)
		ids = append(ids, e.id)
	}
	rows.Close()
	if rows.Err() != nil {
		return "", rows.Err()
	}
	social, err := loadSocialContext(ctx, s.Pool, s.SourceID, t.Thread, s.Account, ids, t.GroupNames)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if c, ok := social[e.id]; ok {
			e.speaker = c.Speaker
			e.body = renderSocial(e.body, c, true)
		}
		if strings.TrimSpace(e.body) == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("[%s %s]: %s", e.speaker, e.sent.In(beijing).Format("2006-01-02 15:04"), strings.Join(strings.Fields(e.body), " ")))
	}
	return strings.Join(lines, "\n"), nil
}

func scheduledRelationship(c *model.ChatContext, t *Turn, account string) {
	if c.Group && (t.EventKind == "qq_group_open" || t.Message.Actor == account) {
		c.ActorFriend = true
		c.ActorScore = c.Score
	}
}
func lifeFeedContext(title, link, summary, impression string, video bool) string {
	if video {
		return "视频卡片已展示标题和封面，不要总结或解释视频，只说一句真实反应。\n标题：" + title + "\n感想：" + impression
	}
	text := "标题：" + title
	if PublicFeedURL(link) {
		text += "\n来源链接：" + link
	}
	return text + "\n摘要：" + summary + "\n感想：" + impression
}

const freshGroupCare = `FROM memory_fact_contents m WHERE m.source_id=$1 AND m.active AND m.external_allowed AND m.visibility_level='chat_shareable' AND m.thread_id=$2 AND m.visibility='GROUP_ONLY' AND ` + admittedMemoryFact + ` AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id) AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=m.source_id AND r.actor_id=m.subject AND r.score>=60)
 AND NOT EXISTS(SELECT FROM bot_recent_openings o WHERE o.source_id=m.source_id AND o.thread_id<>m.thread_id AND o.mentioned_at>now()-interval '48 hours'
 AND o.dedup_key IN ('memory:'||m.id,'topic:'||md5(lower(regexp_replace(m.fact_key,'[[:space:][:punct:]]','','g')))))
 AND m.valid_from>=now()-interval '24 hours'
 AND NOT EXISTS(SELECT FROM proactive_memory_mentions x WHERE x.thread_id=m.thread_id AND x.topic_key=m.fact_key AND x.mentioned_at>now()-interval '72 hours')`
