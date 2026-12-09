package store

import (
	"context"
	"strings"
	"unicode"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

func stickerKeywords(query string) []string {
	words := sticker.ParseTags(query)
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.ToLower(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, word := range words {
		add(word)
		r := []rune(word)
		if len(r) > 4 {
			for i := 0; i+1 < len(r); i++ {
				if unicode.Is(unicode.Han, r[i]) && unicode.Is(unicode.Han, r[i+1]) {
					add(string(r[i : i+2]))
				}
			}
		}
	}
	clusters := [][]string{
		{"笑", "笑死", "哈哈", "乐", "绷不住"}, {"无语", "汗", "翻白眼", "尬"}, {"震惊", "卧槽", "离谱", "吃惊"},
		{"哭", "难过", "委屈", "抱抱"}, {"赞", "牛", "厉害", "666"}, {"疑惑", "问号", "懵"}, {"开心", "好耶", "高兴"},
		{"生气", "气死", "烦"}, {"害羞", "贴贴", "可爱"}, {"困", "晚安", "摸鱼"},
	}
	for _, cluster := range clusters {
		hit := false
		for _, word := range cluster {
			if strings.Contains(query, word) {
				hit = true
			}
		}
		if hit {
			for _, word := range cluster {
				add(word)
			}
		}
	}
	return out
}

func stickerSkipsCooldown(pure bool, user string, userSentSticker bool) bool {
	return pure || sticker.Requested(user) || userSentSticker
}

func stickerCount(segments []qq.Segment) int {
	n := 0
	for _, seg := range segments {
		if sticker.ClassifySegment(seg) == "sticker" {
			n++
		}
	}
	return n
}

func stickerBattleHint(current []qq.Segment, text string, recent [][]qq.Segment) string {
	n := stickerCount(current)
	count := n
	for _, segments := range recent {
		if stickerCount(segments) == 0 {
			break
		}
		count += stickerCount(segments)
	}
	if (n > 0 && strings.TrimSpace(text) == "") || count >= 2 {
		return "对方发了纯表情包或连续发了表情包，正在斗图；优先回一张贴合氛围的表情包，可直接纯图回应或配极短一句吐槽，不要机械描述对方发的图。"
	}
	return ""
}

func (s *QQStore) stickerBattleState(ctx context.Context, t *Turn) (string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT q.text_body,q.segments,e.id::text FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND e.seq<=$4 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq DESC LIMIT 4`, s.SourceID, t.Thread, t.Message.Actor, t.Watermark)
	if err != nil {
		return "", err
	}
	var all [][]qq.Segment
	var text string
	var ids []string
	for rows.Next() {
		var body, id string
		var segments []qq.Segment
		if err = rows.Scan(&body, &segments, &id); err != nil {
			rows.Close()
			return "", err
		}
		if len(all) == 0 {
			text = body
			t.Message.Segments = segments
		}
		all = append(all, segments)
		ids = append(ids, id)
	}
	rows.Close()
	if rows.Err() != nil {
		return "", rows.Err()
	}
	if len(all) == 0 {
		return "", nil
	}
	social, e := loadSocialContext(ctx, s.Pool, s.SourceID, t.Thread, s.Account, ids, t.GroupNames)
	if e != nil {
		return "", e
	}
	for i, id := range ids {
		if c, ok := social[id]; ok {
			all[i] = c.Segments
		}
	}
	t.UserSentSticker = stickerCount(all[0]) > 0
	return stickerBattleHint(all[0], text, all[1:]), nil
}
