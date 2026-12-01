package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

type ChatImage struct {
	Event     string
	Reference qq.Segment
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
			if key, ref := sticker.Reference(seg); key != "" && ref.Type == "image" && len(images) < 3 {
				images = append(images, ChatImage{Event: event, Reference: ref})
			}
		}
	}
	return images, rows.Err()
}

func ChatImageData(raw []byte) (string, error) {
	clean, err := stickerPixels(raw)
	if err != nil {
		return "", err
	}
	return "data:" + http.DetectContentType(clean) + ";base64," + base64.StdEncoding.EncodeToString(clean), nil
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
