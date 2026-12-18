package store

import (
	"context"
	"encoding/json"
	"strings"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

type socialContext struct {
	Segments                              []qq.Segment
	Actor, Speaker, QuoteActor, QuoteText string
	QuoteActorName                        string
	Quoted, QuoteBot                      bool
	Names                                 map[string]string
	Account                               string
}

func displayMember(names map[string]string, id string, fallback ...string) string {
	name := qq.CleanName(names[id])
	if name == "" && len(fallback) > 0 {
		name = qq.CleanName(fallback[0])
	}
	if name != "" {
		for other, value := range names {
			if other != id && qq.CleanName(value) == name {
				return name + "·" + memberSuffix(id)
			}
		}
		return name
	}
	return "群友·" + memberSuffix(id)
}

func memberSuffix(id string) string {
	r := []rune(id)
	return string(r[max(0, len(r)-4):])
}

func botName(names map[string]string, account string) string {
	if name := qq.CleanName(names[account]); name != "" {
		return displayMember(names, account)
	}
	return "星奈"
}

func addressedToBot(c socialContext) bool {
	if c.QuoteBot {
		return true
	}
	for _, seg := range c.Segments {
		if seg.Type == "poke" || seg.Type == "at" && qq.NormalizeMention(seg.Data["qq"]) == c.Account {
			return true
		}
	}
	return false
}

// renderSocial is shared by dialogue, ambient context and extraction input.
// The supplied body retains each caller's own text budget.
func renderSocial(body string, c socialContext, group bool) string {
	var media, mentions []string
	for _, seg := range c.Segments {
		switch seg.Type {
		case "bilibili_video":
			media = append(media, "[分享了哔哩哔哩视频]")
		case "poke":
			media = append(media, "[戳了戳你]")
		case "face":
			media = append(media, "[QQ表情]")
		case "forward":
			media = append(media, "[合并转发消息]")
		case "image", "mface":
			media = append(media, sticker.MediaLabel(sticker.ClassifySegment(seg), seg.Data["summary"]))
		case "at":
			if !group {
				continue
			}
			id := qq.NormalizeMention(seg.Data["qq"])
			if id == c.Account {
				mentions = append(mentions, "@你("+botName(c.Names, c.Account)+")")
			} else if id == "all" {
				mentions = append(mentions, "@全体成员")
			} else if qq.ID(id).Positive() {
				mentions = append(mentions, "@"+displayMember(c.Names, id, seg.Data["name"]))
			}
		}
	}
	if len(media) > 0 {
		body = strings.TrimSpace(body + " " + strings.Join(media, " "))
	}
	if len(mentions) > 0 {
		body = strings.Join(mentions, " ") + " " + body
	}
	if c.Quoted {
		name := "对方"
		if group {
			name = displayMember(c.Names, c.QuoteActor, c.QuoteActorName)
		} else if c.QuoteActorName != "" {
			name = qq.CleanName(c.QuoteActorName)
		}
		if c.QuoteBot && group {
			name = "你(" + botName(c.Names, c.Account) + ")"
		} else if c.QuoteBot {
			name = "你"
		}
		quote := sticker.Bound(strings.Join(strings.Fields(c.QuoteText), " "), 120)
		prefix := "[回复 " + name
		if quote != "" {
			prefix += ": \"" + quote + "\""
		}
		body = prefix + "] " + body
	}
	return strings.TrimSpace(body)
}

func socialDirection(c socialContext) string {
	var directions []string
	for _, seg := range c.Segments {
		if seg.Type == "poke" {
			directions = append(directions, "戳了戳你")
			continue
		}
		if seg.Type != "at" {
			continue
		}
		id := qq.NormalizeMention(seg.Data["qq"])
		if id == c.Account {
			directions = append(directions, "@你")
		} else if id == "all" {
			directions = append(directions, "@全体成员")
		} else if qq.ID(id).Positive() {
			directions = append(directions, "@"+displayMember(c.Names, id, seg.Data["name"]))
		}
	}
	if c.Quoted {
		if c.QuoteBot {
			directions = append(directions, "回复你")
		} else {
			directions = append(directions, "回复"+displayMember(c.Names, c.QuoteActor))
		}
	}
	if len(directions) == 0 {
		return "群内公开发言"
	}
	return strings.Join(directions, " / ")
}

// This helper performs database reads only, so extraction can use it inside its
// existing short transaction. NapCat names are supplied as an optional snapshot.
func loadSocialContext(ctx context.Context, q memoryReader, source, thread, account string, ids []string, cached map[string]string) (map[string]socialContext, error) {
	if len(ids) == 0 {
		return map[string]socialContext{}, nil
	}
	names := map[string]string{}
	rows, err := q.Query(ctx, `SELECT DISTINCT ON(e.actor_id) e.actor_id,q.sender_name FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND e.thread_id=$2 AND NOT q.anonymous AND btrim(q.sender_name)<>'' ORDER BY e.actor_id,e.seq DESC`, source, thread)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, name string
		if err = rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, err
		}
		names[id] = qq.CleanName(name)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	for id, name := range cached {
		if name = qq.CleanName(name); name != "" {
			names[id] = name
		}
	}
	rows, err = q.Query(ctx, `SELECT e.id::text,e.actor_id,CASE WHEN q.anonymous THEN '匿名群友' ELSE q.sender_name END,coalesce(c.segments,q.segments),
 coalesce(ref.bot,false),coalesce(ref.actor,''),coalesce(ref.body,''),ref.actor IS NOT NULL
 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
 LEFT JOIN LATERAL (
 SELECT * FROM (
 SELECT false AS bot,original.actor_id AS actor,left(coalesce(cold.text_body,body.text_body),120) AS body
 FROM events original JOIN qq_messages body ON body.event_id=original.id LEFT JOIN conversation_messages_cold cold ON cold.event_id=original.id
 WHERE original.source_id=$1 AND original.thread_id=$2 AND (original.id=tm.quoted_event_id OR body.platform_message_id=q.reply_to_message_id)
 AND (body.text_body<>'' OR body.segments<>'[]'::jsonb OR cold.text_body<>'' OR cold.segments<>'[]'::jsonb)
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=original.id)
 UNION ALL
 SELECT true,$4::text,left(coalesce((SELECT string_agg(seg#>>'{data,text}','' ORDER BY idx) FROM jsonb_array_elements(CASE WHEN jsonb_typeof(coalesce(cold.segments,o.payload->'message'))='array' THEN coalesce(cold.segments,o.payload->'message') ELSE '[]'::jsonb END) WITH ORDINALITY part(seg,idx) WHERE seg->>'type'='text'),''),120)
 FROM actions a JOIN outbox o ON o.action_id=a.id LEFT JOIN conversation_replies_cold cold ON cold.action_id=a.id
 WHERE a.source_id=$1 AND a.thread_id=$2 AND o.status='confirmed'
 AND (a.id=tm.quoted_action_id OR EXISTS(SELECT FROM message_anchors anchor
  WHERE anchor.source_id=$1 AND anchor.thread_id=$2 AND anchor.platform_message_id=q.reply_to_message_id
  AND anchor.action_id=a.id) OR o.platform_message_id=q.reply_to_message_id)
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=a.event_id)
 ) refs ORDER BY bot DESC LIMIT 1
 ) ref ON true
 WHERE e.source_id=$1 AND e.thread_id=$2 AND e.id=ANY($3::uuid[])`, source, thread, ids, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]socialContext{}
	for rows.Next() {
		var id string
		var raw []byte
		c := socialContext{Names: names, Account: account}
		if err = rows.Scan(&id, &c.Actor, &c.Speaker, &raw, &c.QuoteBot, &c.QuoteActor, &c.QuoteText, &c.Quoted); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &c.Segments); err != nil {
			return nil, err
		}
		c = replySnapshot(c)
		result[id] = c
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	// Protocol names are only a display fallback, after roster and actual speech.
	for _, c := range result {
		for _, seg := range c.Segments {
			id := qq.NormalizeMention(seg.Data["qq"])
			if seg.Type == "at" && qq.ID(id).Positive() && names[id] == "" {
				if name := qq.CleanName(seg.Data["name"]); name != "" {
					names[id] = name
				}
			}
		}
	}
	for id, c := range result {
		if c.Speaker != "匿名群友" {
			c.Speaker = displayMember(names, c.Actor, c.Speaker)
		}
		result[id] = c
	}
	var keys []string
	for _, c := range result {
		for _, seg := range c.Segments {
			if key, _ := sticker.Reference(seg); key != "" {
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return result, nil
	}
	knownRows, err := q.Query(ctx, `SELECT asset_key,origin_asset_key FROM qq_media_items WHERE source_id=$1 AND state='ready' AND (thread_id IS NULL OR thread_id=$2) AND (asset_key=ANY($3::text[]) OR origin_asset_key=ANY($3::text[]))`, source, thread, keys)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for knownRows.Next() {
		var key, origin string
		if err = knownRows.Scan(&key, &origin); err != nil {
			knownRows.Close()
			return nil, err
		}
		known[key] = true
		known[origin] = true
	}
	knownRows.Close()
	if knownRows.Err() != nil {
		return nil, knownRows.Err()
	}
	for _, c := range result {
		for i, seg := range c.Segments {
			key, _ := sticker.Reference(seg)
			if key != "" && known[key] && seg.Type == "image" {
				if c.Segments[i].Data == nil {
					c.Segments[i].Data = map[string]string{}
				}
				c.Segments[i].Data["sub_type"] = "1"
			}
		}
	}
	return result, nil
}

func replySnapshot(c socialContext) socialContext {
	if c.Quoted {
		return c
	}
	for _, seg := range c.Segments {
		if seg.Type == "reply" && (seg.Data["quoted_text"] != "" || seg.Data["quoted_sender_id"] != "" || seg.Data["quoted_bot"] == "1") {
			c.Quoted = true
			c.QuoteBot = seg.Data["quoted_bot"] == "1"
			c.QuoteActor = seg.Data["quoted_sender_id"]
			c.QuoteText = seg.Data["quoted_text"]
			c.QuoteActorName = qq.CleanName(seg.Data["quoted_sender_name"])
			break
		}
	}
	return c
}

func mainGroupCandidate(proactive, trigger, quoted, topologyOrSocial, sameTopic, sameActor bool) bool {
	return proactive || trigger || quoted || topologyOrSocial || sameTopic || sameActor
}
