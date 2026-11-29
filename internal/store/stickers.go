package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

const MaxStickerBytes = sticker.MaxBytes

var ErrSticker = errors.New("invalid sticker or quota exceeded")

type Sticker struct {
	ID                      int64
	Scope, Kind, Tag, State string
	VisionState, Suggestion string
	HasImage                bool
}

func validStickerTag(tag string) bool {
	return sticker.ValidTag(tag)
}

var StickerTags = sticker.Tags

func (l Library) stickerScope(ctx context.Context, tx pgx.Tx, kind, target string) (source, thread string, err error) {
	if err = tx.QueryRow(ctx, `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, l.Account).Scan(&source); err != nil {
		return
	}
	if kind == "public" && target == "" {
		return
	}
	if (kind != "dm" && kind != "group") || !qq.ID(target).Positive() {
		err = ErrSticker
		return
	}
	err = tx.QueryRow(ctx, `SELECT t.id::text FROM threads t WHERE t.logical_key=$1 AND t.kind=$2
      AND EXISTS(SELECT 1 FROM events e WHERE e.thread_id=t.id AND e.source_id=$3 AND e.kind='qq_message')`,
		"qq:"+l.Account+":"+kind+":"+target, kind, source).Scan(&thread)
	return
}

func (l Library) SetStickerScope(ctx context.Context, kind, target string, collect, send bool) error {
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, thread, err := l.stickerScope(ctx, tx, kind, target)
	if err != nil || thread == "" {
		return ErrSticker
	}
	_, err = tx.Exec(ctx, `INSERT INTO qq_media_scopes(thread_id,collect,send) VALUES($1,$2,$3)
       ON CONFLICT(thread_id) DO UPDATE SET collect=EXCLUDED.collect,send=EXCLUDED.send`, thread, collect, send)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (l Library) ImportSticker(ctx context.Context, kind, target, tag string, raw []byte, vision bool) error {
	if !validStickerTag(tag) || len(raw) == 0 || len(raw) > MaxStickerBytes {
		return ErrSticker
	}
	clean, err := stickerPixels(raw)
	if err != nil {
		return ErrSticker
	}
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	source, thread, err := l.stickerScope(ctx, tx, kind, target)
	if err != nil {
		return err
	}
	digest, err := saveStickerBlob(ctx, tx, clean)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO qq_media_items(source_id,thread_id,asset_key,blob_sha,tag,state,vision_state)
      VALUES($1,NULLIF($2,'')::uuid,'sha:'||$3,$3,$4,'ready',CASE WHEN $5 THEN 'queued' ELSE '' END)
      ON CONFLICT(source_id,thread_id,asset_key) DO NOTHING`, source, thread, digest, tag, vision)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM qq_media_blobs b WHERE b.sha256=$1 AND NOT EXISTS(SELECT 1 FROM qq_media_items m WHERE m.blob_sha=b.sha256)`, digest); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (l Library) Stickers(ctx context.Context) ([]Sticker, error) {
	rows, err := l.Pool.Query(ctx, `SELECT m.id,COALESCE(t.kind||':'||COALESCE(t.group_id,t.owner_id),'public'),
      CASE WHEN m.face_id IS NOT NULL THEN 'face' ELSE coalesce(m.platform_ref->>'type','image') END,m.tag,CASE WHEN m.platform_ref->>'type'='image' AND m.state<>'revoked' THEN CASE WHEN m.capture_attempts>=3 AND m.capture_after<=now() THEN 'capture_failed' ELSE 'capturing' END ELSE m.state END,m.vision_state,m.vision_suggestion,m.blob_sha IS NOT NULL
      FROM qq_media_items m JOIN sources s ON s.id=m.source_id LEFT JOIN threads t ON t.id=m.thread_id
      WHERE s.kind='qq_onebot11' AND s.account_id=$1 ORDER BY m.id DESC LIMIT 100`, l.Account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Sticker])
}

func (l Library) UpdateSticker(ctx context.Context, id int64, tag string, revoke bool) error {
	if !revoke && !validStickerTag(tag) {
		return ErrSticker
	}
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(64021)`); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE qq_media_items m SET tag=$3,state=CASE WHEN $4 THEN 'revoked' ELSE 'ready' END,
       blob_sha=CASE WHEN $4 THEN NULL ELSE m.blob_sha END,platform_ref=CASE WHEN $4 THEN NULL ELSE m.platform_ref END,revision=revision+1,
       vision_state=CASE WHEN $4 OR m.vision_state='running' THEN '' ELSE m.vision_state END,
       vision_suggestion=CASE WHEN $4 THEN '' ELSE m.vision_suggestion END FROM sources s
       WHERE m.id=$1 AND m.source_id=s.id AND s.kind='qq_onebot11' AND s.account_id=$2 AND m.state<>'revoked'`,
		id, l.Account, tag, revoke)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrSticker
	}
	if revoke {
		if _, err = tx.Exec(ctx, `DELETE FROM qq_media_blobs b WHERE NOT EXISTS(SELECT 1 FROM qq_media_items m WHERE m.blob_sha=b.sha256)`); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func stickerPixels(raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > MaxStickerBytes {
		return nil, ErrSticker
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg" && format != "gif") || config.Width <= 0 || config.Height <= 0 || config.Width > 16_000_000/config.Height {
		return nil, ErrSticker
	}
	if format == "gif" {
		if !gifWithinBudget(raw) {
			return nil, ErrSticker
		}
		animation, err := gif.DecodeAll(bytes.NewReader(raw))
		if err != nil {
			return nil, ErrSticker
		}
		var clean bytes.Buffer
		if err = gif.EncodeAll(&clean, animation); err != nil || clean.Len() > MaxStickerBytes {
			return nil, ErrSticker
		}
		return clean.Bytes(), nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrSticker
	}
	// Encode only pixels. Embedded metadata and any trailing bytes are discarded.
	var clean bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&clean, img, &jpeg.Options{Quality: 86})
	} else {
		err = png.Encode(&clean, img)
	}
	if err != nil || clean.Len() > MaxStickerBytes {
		return nil, ErrSticker
	}
	return clean.Bytes(), nil
}

// Check frame allocations before DecodeAll expands compressed pixels.
func gifWithinBudget(raw []byte) bool {
	if len(raw) < 13 {
		return false
	}
	pos := 13
	if raw[10]&0x80 != 0 {
		pos += 3 << (uint(raw[10]&7) + 1)
	}
	frames, pixels := 0, 0
	for pos < len(raw) {
		switch raw[pos] {
		case 0x3b:
			return frames > 0
		case 0x21:
			pos += 2
		case 0x2c:
			if pos+10 >= len(raw) {
				return false
			}
			width := int(binary.LittleEndian.Uint16(raw[pos+5 : pos+7]))
			height := int(binary.LittleEndian.Uint16(raw[pos+7 : pos+9]))
			frames++
			pixels += width * height
			if frames > 256 || pixels > 32_000_000 {
				return false
			}
			packed := raw[pos+9]
			pos += 10
			if packed&0x80 != 0 {
				pos += 3 << (uint(packed&7) + 1)
			}
			pos++ // LZW minimum code size.
		default:
			return false
		}
		for {
			if pos >= len(raw) {
				return false
			}
			size := int(raw[pos])
			pos++
			if size == 0 {
				break
			}
			pos += size
		}
	}
	return false
}

func saveStickerBlob(ctx context.Context, tx pgx.Tx, clean []byte) (string, error) {
	sum := sha256.Sum256(clean)
	digest := hex.EncodeToString(sum[:])
	var err error
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(64021)`); err != nil {
		return "", err
	}
	var room bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM qq_media_blobs WHERE sha256=$1)
      OR (SELECT COALESCE(sum(octet_length(body)),0) FROM qq_media_blobs)+$2<=512*1024*1024`, digest, len(clean)).Scan(&room); err != nil || !room {
		if err != nil {
			return "", err
		}
		return "", ErrSticker
	}
	if _, err = tx.Exec(ctx, `INSERT INTO qq_media_blobs(sha256,body) VALUES($1,$2) ON CONFLICT DO NOTHING`, digest, clean); err != nil {
		return "", err
	}
	return digest, nil
}

func (s *QQStore) collectStickers(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string) error {
	if m.Anonymous || (m.Kind != "dm" && m.Kind != "group") {
		return nil
	}
	var collect bool
	for _, seg := range m.Segments {
		key, ref := sticker.Reference(seg)
		if key == "" {
			continue
		}
		if !collect {
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_scopes WHERE thread_id=$1 AND collect)`, thread).Scan(&collect); err != nil || !collect {
				return err
			}
		}
		if _, err := s.saveStickerReference(ctx, tx, event, thread, key, ref, ""); err != nil {
			return err
		}
	}
	return nil
}

func (s *QQStore) saveStickerReference(ctx context.Context, tx pgx.Tx, event, thread, key string, ref qq.Segment, tag string) (bool, error) {
	var face string
	var platform []byte
	if ref.Type == "face" {
		face = ref.Data["id"]
	} else {
		var err error
		platform, err = json.Marshal(ref)
		if err != nil {
			return false, err
		}
	}
	var saved bool
	err := tx.QueryRow(ctx, `WITH item AS (
		INSERT INTO qq_media_items(source_id,thread_id,asset_key,face_id,platform_ref,tag,state)
		SELECT $1,$2,$3,nullif($4,''),$5::jsonb,$6,CASE WHEN $6='' THEN 'pending' ELSE 'ready' END
		WHERE EXISTS(SELECT FROM qq_media_items WHERE source_id=$1 AND thread_id=$2 AND asset_key=$3)
		   OR (SELECT count(*) FROM qq_media_items WHERE thread_id=$2)<128
		ON CONFLICT(source_id,thread_id,asset_key) DO UPDATE SET
		tag=CASE WHEN $6='' THEN qq_media_items.tag ELSE $6 END,
		state=CASE WHEN $6='' THEN qq_media_items.state ELSE 'ready' END,
		revision=qq_media_items.revision+CASE WHEN $6='' OR qq_media_items.tag=$6 THEN 0 ELSE 1 END,
		platform_ref=CASE WHEN qq_media_items.platform_ref IS NULL THEN NULL ELSE excluded.platform_ref END,
		capture_attempts=CASE WHEN qq_media_items.capture_attempts>=3 AND ($6<>'' OR qq_media_items.platform_ref IS DISTINCT FROM excluded.platform_ref) THEN 0 ELSE qq_media_items.capture_attempts END
		WHERE qq_media_items.state<>'revoked' RETURNING id
	), evidence AS (INSERT INTO qq_media_origins(media_id,event_id) SELECT id,$7 FROM item ON CONFLICT DO NOTHING)
	SELECT EXISTS(SELECT FROM item)`, s.SourceID, thread, key, face, platform, tag, event).Scan(&saved)
	return saved, err
}

func (s *QQStore) bookmarkSticker(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, tag string) error {
	reply := func(body string) error { return s.participationReply(ctx, tx, m, event, thread, body) }
	if !validStickerTag(tag) || m.ReplyID == "" {
		return reply("请引用同会话的表情或图片，并指定标签：" + strings.Join(sticker.Tags, "、") + "。")
	}
	var origin string
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT e.id::text,coalesce(c.segments,q.segments) FROM events e JOIN qq_messages q ON q.event_id=e.id
		LEFT JOIN conversation_messages_cold c ON c.event_id=e.id WHERE e.source_id=$1 AND e.thread_id=$2 AND q.platform_message_id=$3 AND NOT q.anonymous
		AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)`, s.SourceID, thread, m.ReplyID).Scan(&origin, &raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if len(raw) > 0 {
		var segs []qq.Segment
		if err = json.Unmarshal(raw, &segs); err != nil {
			return err
		}
		for _, seg := range segs {
			key, ref := sticker.Reference(seg)
			if key == "" {
				continue
			}
			saved, err := s.saveStickerReference(ctx, tx, origin, thread, key, ref, tag)
			if err != nil {
				return err
			}
			if saved {
				return reply("已收藏，可在表情库查看。")
			}
			return reply("这份素材已撤销，或会话表情库已满。")
		}
		// A queue eviction can clear the ingress payload after an authorized capture.
		var saved bool
		if err = tx.QueryRow(ctx, `WITH picked AS(SELECT min(m.id) AS id FROM qq_media_items m JOIN qq_media_origins o ON o.media_id=m.id WHERE m.source_id=$1 AND m.thread_id=$2 AND o.event_id=$3 AND m.state<>'revoked'),
			tagged AS(UPDATE qq_media_items SET state='ready',tag=$4,revision=revision+1 FROM picked WHERE qq_media_items.id=picked.id RETURNING 1)
			SELECT EXISTS(SELECT FROM tagged)`, s.SourceID, thread, origin, tag).Scan(&saved); err != nil {
			return err
		}
		if saved {
			return reply("已更新收藏标签。")
		}
	}
	return reply("没有找到同会话中可收藏的表情或图片。")
}

func (s *QQStore) chooseSticker(ctx context.Context, tx pgx.Tx, t *Turn, reply string) (id, version int64, err error) {
	var user string
	if err = tx.QueryRow(ctx, `SELECT text_body FROM qq_messages WHERE event_id=$1`, t.Event).Scan(&user); err != nil {
		return
	}
	tag := sticker.Emotion(user, reply)
	if tag == "" {
		return
	}
	var lock bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,603))`, s.SourceID).Scan(&lock); err != nil || !lock {
		return
	}
	err = tx.QueryRow(ctx, `SELECT m.id,m.revision FROM qq_media_items m
      WHERE m.source_id=$1 AND (m.thread_id IS NULL OR m.thread_id=$2) AND m.state='ready' AND m.tag=$4 AND coalesce(m.platform_ref->>'type','')<>'image'
      AND NOT EXISTS(SELECT FROM qq_media_scopes scope WHERE scope.thread_id=$2 AND NOT scope.send)
      AND NOT EXISTS(SELECT 1 FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=$3 AND r.media_optout)
      AND (m.asset_key LIKE 'sha:%' OR EXISTS(SELECT 1 FROM qq_media_origins r WHERE r.media_id=m.id
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=r.event_id)))
      AND NOT EXISTS(SELECT 1 FROM actions a JOIN outbox o ON o.action_id=a.id
        WHERE a.thread_id=$2 AND a.qq_media_id IS NOT NULL AND o.status IN ('pending','sending','confirmed','unknown','needs_attention')
        AND (a.created_at>now()-interval '2 minutes' OR (a.qq_media_id=m.id AND a.created_at>now()-interval '30 minutes')))
      AND (SELECT count(*) FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.source_id=$1 AND a.qq_media_id IS NOT NULL
        AND a.created_at>now()-interval '10 minutes' AND o.status IN ('pending','sending','confirmed','unknown','needs_attention'))<10
      ORDER BY (m.thread_id=$2) DESC NULLS LAST,random() LIMIT 1`, s.SourceID, t.Thread, t.Message.Actor, tag).Scan(&id, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	if err == nil && id > 0 {
		slog.InfoContext(ctx, "聊天表情已选中", "id", id, "tag", tag, "thread", t.Thread)
	}
	return
}

// A revoked or unavailable sticker leaves the already authorized text intact.
// The outbox stores the immutable media reference, rather than copying image bytes.
func (s *QQStore) StickerSegment(ctx context.Context, d *QQDelivery, p qq.Policy) (json.RawMessage, error) {
	if !p.SendMedia || d.MediaID == 0 {
		return nil, nil
	}
	var raw, platform []byte
	var face, hash string
	err := s.Pool.QueryRow(ctx, `SELECT b.body,COALESCE(m.face_id,''),COALESCE(b.sha256,''),m.platform_ref FROM qq_media_items m
      LEFT JOIN qq_media_blobs b ON b.sha256=m.blob_sha
      WHERE m.id=$1 AND m.revision=$2 AND m.source_id=$4 AND m.state='ready' AND (m.thread_id IS NULL OR m.thread_id=$3)
      AND NOT EXISTS(SELECT FROM qq_media_scopes scope WHERE scope.thread_id=$3 AND NOT scope.send)
      AND NOT EXISTS(SELECT 1 FROM events e JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
        WHERE e.id=$5 AND r.media_optout)
      AND (m.asset_key LIKE 'sha:%' OR EXISTS(SELECT 1 FROM qq_media_origins r WHERE r.media_id=m.id
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=r.event_id)))`,
		d.MediaID, d.MediaVersion, d.ThreadID, s.SourceID, d.EventID).Scan(&raw, &face, &hash, &platform)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(platform) > 0 {
		var ref qq.Segment
		if json.Unmarshal(platform, &ref) != nil {
			return nil, nil
		}
		if key, safe := sticker.Reference(ref); key != "" && safe.Type == "mface" {
			return json.Marshal(safe)
		}
		return nil, nil
	}
	if face != "" {
		return json.Marshal(qq.Segment{Type: "face", Data: map[string]string{"id": face}})
	}
	sum := sha256.Sum256(raw)
	if len(raw) == 0 || len(raw) > MaxStickerBytes || hex.EncodeToString(sum[:]) != hash {
		return nil, nil
	}
	return json.Marshal(qq.Segment{Type: "image", Data: map[string]string{"file": "base64://" + base64.StdEncoding.EncodeToString(raw)}})
}

type StickerVision struct {
	ID, Revision int64
	Data         string
}

func (s *QQStore) ClaimStickerVision(ctx context.Context) (*StickerVision, error) {
	job := &StickerVision{}
	var raw []byte
	err := s.Pool.QueryRow(ctx, `WITH abandoned AS (
       UPDATE qq_media_items SET vision_state='failed',vision_until=NULL
       WHERE source_id=$1 AND vision_state='running' AND vision_until<=now()
     ), candidate AS (
       SELECT m.id FROM qq_media_items m JOIN qq_media_blobs b ON b.sha256=m.blob_sha
       WHERE m.source_id=$1 AND m.state IN ('ready','pending') AND m.vision_state='queued'
       ORDER BY m.id LIMIT 1 FOR UPDATE OF m SKIP LOCKED
     ) UPDATE qq_media_items m SET vision_state='running',vision_until=now()+interval '30 seconds'
       FROM candidate c,qq_media_blobs b WHERE m.id=c.id AND b.sha256=m.blob_sha RETURNING m.id,m.revision,b.body`,
		s.SourceID).Scan(&job.ID, &job.Revision, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	job.Data = "data:" + http.DetectContentType(raw) + ";base64," + base64.StdEncoding.EncodeToString(raw)
	return job, nil
}

func (s *QQStore) StickerVisionActive(ctx context.Context, job *StickerVision) bool {
	var active bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM qq_media_items
      WHERE id=$1 AND revision=$2 AND source_id=$3 AND state IN ('ready','pending') AND vision_state='running' AND vision_until>now())`,
		job.ID, job.Revision, s.SourceID).Scan(&active)
	return err == nil && active
}

func (s *QQStore) CompleteStickerVision(ctx context.Context, job *StickerVision, label string, callErr error) error {
	state := "done"
	if callErr != nil || !validStickerTag(label) {
		if label != "跳过" || callErr != nil {
			state = "failed"
		}
		label = ""
	}
	_, err := s.Pool.Exec(ctx, `UPDATE qq_media_items SET vision_suggestion=$4,vision_state=$5,vision_until=NULL,
      tag=CASE WHEN $4<>'' THEN $4 ELSE tag END,state=CASE WHEN $4<>'' THEN 'ready' ELSE state END,
      revision=revision+CASE WHEN $4<>'' AND tag<>$4 THEN 1 ELSE 0 END
      WHERE id=$1 AND revision=$2 AND source_id=$3 AND state IN ('ready','pending') AND vision_state='running' AND vision_until>now()`,
		job.ID, job.Revision, s.SourceID, label, state)
	if err == nil {
		slog.InfoContext(ctx, "表情视觉打标完成", "id", job.ID, "tag", label, "state", state)
	}
	return err
}

func (l Library) StickerPreview(ctx context.Context, id int64) ([]byte, error) {
	var raw []byte
	err := l.Pool.QueryRow(ctx, `SELECT b.body FROM qq_media_items m JOIN sources s ON s.id=m.source_id
		JOIN qq_media_blobs b ON b.sha256=m.blob_sha
		WHERE m.id=$1 AND s.account_id=$2 AND s.kind='qq_onebot11' AND m.state<>'revoked'`, id, l.Account).Scan(&raw)
	return raw, err
}
