package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

type ChatImage struct {
	Event         string
	Reference     qq.Segment
	Source        qq.Segment
	Kind, Summary string
	KnownTags     []string
	FromForward   bool
}

// Only images in this turn's incoming messages enter the visual request.
func (s *QQStore) ChatImages(ctx context.Context, t *Turn) ([]ChatImage, error) {
	rows, err := s.Pool.Query(ctx, `SELECT e.id::text,q.segments FROM events e JOIN qq_messages q ON q.event_id=e.id
		WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3
		AND e.seq BETWEEN (SELECT seq FROM events WHERE id=$4) AND $5
		AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq`,
		s.SourceID, t.Thread, t.Message.Actor, t.Event, t.Watermark)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var images []ChatImage
	for rows.Next() {
		var event string
		var raw []byte
		if err = rows.Scan(&event, &raw); err != nil {
			return nil, err
		}
		var segments []qq.Segment
		if err = json.Unmarshal(raw, &segments); err != nil {
			return nil, err
		}
		for _, seg := range segments {
			if ref, ok := sticker.Preview(seg); ok && len(images) < 9 {
				images = append(images, ChatImage{Event: event, Reference: ref, Source: seg, Kind: sticker.ClassifySegment(seg), Summary: seg.Data["summary"]})
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range images {
		known, tags, e := s.KnownChatSticker(ctx, t.Thread, images[i].Source, nil)
		if e != nil {
			return nil, e
		}
		images[i].KnownTags = tags
		if known {
			images[i].Kind = "sticker"
		}
	}
	return images, nil
}

// Only local metadata is consulted; image downloads happen in the worker.
func (s *QQStore) KnownChatSticker(ctx context.Context, thread string, seg qq.Segment, raw []byte) (bool, []string, error) {
	key, _ := sticker.Reference(seg)
	if key != "" {
		known, tags, err := s.knownChatSticker(ctx, thread, key, "")
		if err != nil || known {
			return known, tags, err
		}
	}
	if len(raw) == 0 || len(raw) > MaxStickerBytes {
		return false, nil, nil
	}
	clean, err := stickerPixelsContext(ctx, raw)
	if err != nil {
		return false, nil, nil
	}
	sum := sha256.Sum256(clean)
	return s.knownChatSticker(ctx, thread, "", hex.EncodeToString(sum[:]))
}

const knownChatStickerSQL = `SELECT count(*)>0,coalesce(array_agg(DISTINCT u.label) FILTER(WHERE u.label<>''),'{}')
 FROM qq_media_items m LEFT JOIN LATERAL unnest(m.tags) AS u(label) ON true
 WHERE m.source_id=$1 AND m.state='ready' AND (m.thread_id IS NULL OR m.thread_id=$4)
 AND (($2<>'' AND (m.asset_key=$2 OR m.origin_asset_key=$2)) OR ($3<>'' AND m.content_sha=$3))`

func (s *QQStore) knownChatSticker(ctx context.Context, thread, key, hash string) (bool, []string, error) {
	var known bool
	var tags []string
	err := s.Pool.QueryRow(ctx, knownChatStickerSQL, s.SourceID, key, hash, thread).Scan(&known, &tags)
	return known, tags, err
}

func ChatImageData(raw []byte) (string, error) {
	return PrepareChatVisionImage(context.Background(), raw)
}

// Text attachments stay in this turn and are never imported into the knowledge library.
func (s *QQStore) ChatFiles(ctx context.Context, t *Turn) ([]ChatImage, error) {
	rows, err := s.Pool.Query(ctx, `SELECT e.id::text,q.segments,q.text_body FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND e.seq BETWEEN (SELECT seq FROM events WHERE id=$4) AND $5 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq`, s.SourceID, t.Thread, t.Message.Actor, t.Event, t.Watermark)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []ChatImage
	for rows.Next() {
		var event, text string
		var raw []byte
		if err = rows.Scan(&event, &raw, &text); err != nil {
			return nil, err
		}
		if event == t.Event {
			t.Message.Text = text
		}
		var segments []qq.Segment
		if err = json.Unmarshal(raw, &segments); err != nil {
			return nil, err
		}
		for _, seg := range segments {
			if seg.Type == "file" && len(files) < 3 {
				files = append(files, ChatImage{Event: event, Reference: seg})
			}
		}
	}
	return files, rows.Err()
}

func (s *QQStore) ChatForwards(ctx context.Context, t *Turn) ([]ChatImage, error) {
	rows, err := s.Pool.Query(ctx, `SELECT e.id::text,q.segments FROM events e JOIN qq_messages q ON q.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND e.seq BETWEEN (SELECT seq FROM events WHERE id=$4) AND $5
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq`, s.SourceID, t.Thread, t.Message.Actor, t.Event, t.Watermark)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var forwards []ChatImage
	for rows.Next() {
		var event string
		var raw []byte
		if err = rows.Scan(&event, &raw); err != nil {
			return nil, err
		}
		var segments []qq.Segment
		if err = json.Unmarshal(raw, &segments); err != nil {
			return nil, err
		}
		for _, seg := range segments {
			if seg.Type == "forward" && seg.Data["id"] != "" {
				forwards = append(forwards, ChatImage{Event: event, Reference: seg})
			}
		}
	}
	return forwards, rows.Err()
}
