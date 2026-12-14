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
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

const MaxStickerBytes = sticker.MaxBytes

var ErrSticker = errors.New("invalid sticker or quota exceeded")

type Sticker struct {
	ID                          int64
	Scope, Kind, Tag, State     string
	VisionState, Suggestion     string
	HasImage                    bool
	Tags                        []string
	Description, StorageBackend string
	TasteScore                  int
	TasteReason                 string
	IsManual                    bool
	UseCount                    int
	LastUsedAt                  *time.Time
}

func validStickerTag(tag string) bool {
	return sticker.ValidTag(tag)
}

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

type StickerScope struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Send   bool   `json:"send"`
}

func (l Library) StickerScopes(ctx context.Context) ([]StickerScope, error) {
	rows, err := l.Pool.Query(ctx, `SELECT t.kind,coalesce(nullif(t.group_id,''),t.owner_id),sc.send
 FROM qq_media_scopes sc JOIN threads t ON t.id=sc.thread_id
 WHERE EXISTS(SELECT 1 FROM events e JOIN sources s ON s.id=e.source_id WHERE e.thread_id=t.id AND s.kind='qq_onebot11' AND s.account_id=$1)
 ORDER BY sc.send ASC,t.kind,coalesce(nullif(t.group_id,''),t.owner_id)`, l.Account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StickerScope{}
	for rows.Next() {
		var x StickerScope
		if err = rows.Scan(&x.Kind, &x.Target, &x.Send); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (l Library) DeleteStickerScope(ctx context.Context, kind, target string) error {
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, thread, err := l.stickerScope(ctx, tx, kind, target)
	if err != nil || thread == "" {
		return ErrSticker
	}
	if _, err = tx.Exec(ctx, `DELETE FROM qq_media_scopes WHERE thread_id=$1`, thread); err != nil {
		return err
	}
	return tx.Commit(ctx)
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

func (l Library) ImportSticker(ctx context.Context, kind, target, tag string, raw []byte, vision bool, description ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !validStickerTag(tag) {
		return ErrSticker
	}
	clean, err := stickerPixelsContext(ctx, raw)
	if err != nil {
		return err
	}
	blob, err := putSticker(ctx, l.blobStore(), clean)
	if err != nil {
		return err
	}
	// Rollback (if any), release the object lock, then clean an unreferenced upload.
	defer l.cleanupStickerBlob(ctx, blob.backend, blob.key)
	defer blob.release()
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	source, thread, err := l.stickerScope(ctx, tx, kind, target)
	if err != nil {
		return err
	}
	tags := sticker.ParseTags(tag)
	desc := ""
	if len(description) > 0 {
		desc = sticker.Bound(description[0], 500)
	}
	if _, err = tx.Exec(ctx, `SELECT singleton FROM sticker_global_config FOR UPDATE`); err != nil {
		return err
	}
	var existing int64
	err = tx.QueryRow(ctx, `SELECT id FROM qq_media_items WHERE source_id=$1 AND thread_id IS NOT DISTINCT FROM NULLIF($2,'')::uuid AND state='ready' AND content_sha=$3 ORDER BY id LIMIT 1`, source, thread, blob.sha).Scan(&existing)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE qq_media_items SET is_manual=true,tag=$2,tags=$3,description=$4,revision=revision+1,
 vision_state=CASE WHEN vision_state='running' THEN 'queued' ELSE vision_state END,vision_until=NULL WHERE id=$1`, existing, tags[0], tags, desc)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO qq_media_items(source_id,thread_id,asset_key,blob_sha,tag,tags,description,state,vision_state,storage_backend,storage_key,is_manual,taste_score,origin_asset_key,content_sha)
 VALUES($1,NULLIF($2,'')::uuid,'sha:'||$3,NULLIF($4,''),$5,$6,$7,'ready',CASE WHEN $8 THEN 'queued' ELSE '' END,$9,$10,true,10,'sha:'||$3,$3)
 ON CONFLICT(source_id,thread_id,asset_key) DO UPDATE SET is_manual=true`, source, thread, blob.sha, blob.pgSHA, tags[0], tags, desc, vision, blob.backend, blob.key)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (l Library) Stickers(ctx context.Context) ([]Sticker, error) {
	rows, err := l.Pool.Query(ctx, `SELECT m.id,COALESCE(t.kind||':'||COALESCE(t.group_id,t.owner_id),'public'),
      CASE WHEN m.face_id IS NOT NULL THEN 'face' ELSE coalesce(m.platform_ref->>'type','image') END,m.tag,CASE WHEN m.platform_ref->>'type'='image' AND m.state<>'revoked' THEN CASE WHEN m.capture_attempts>=3 AND m.capture_after<=now() THEN 'capture_failed' ELSE 'capturing' END ELSE m.state END,m.vision_state,m.vision_suggestion,(m.blob_sha IS NOT NULL OR m.storage_key<>'') AND m.state<>'revoked',m.tags,m.description,m.storage_backend
      ,m.taste_score,m.taste_reason,m.is_manual,m.use_count,m.last_used_at FROM qq_media_items m JOIN sources s ON s.id=m.source_id LEFT JOIN threads t ON t.id=m.thread_id
      WHERE s.kind='qq_onebot11' AND s.account_id=$1 AND m.state<>'revoked' ORDER BY m.id DESC LIMIT 100`, l.Account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Sticker])
}

func (l Library) UpdateSticker(ctx context.Context, id int64, tag string, revoke bool, description ...string) error {
	if !revoke && !validStickerTag(tag) {
		return ErrSticker
	}
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Serialize deletions with admissions/capacity edits; no external IO in this transaction.
	if _, err = tx.Exec(ctx, `SELECT singleton FROM sticker_global_config FOR UPDATE`); err != nil {
		return err
	}
	var exists int64
	err = tx.QueryRow(ctx, `SELECT m.id FROM qq_media_items m JOIN sources s ON s.id=m.source_id WHERE m.id=$1 AND s.kind='qq_onebot11' AND s.account_id=$2 FOR UPDATE OF m`, id, l.Account).Scan(&exists)
	if err != nil {
		return err
	}
	if revoke {
		removed, err := deleteStickers(ctx, tx, []int64{id}, false)
		if err != nil {
			return err
		}
		if err = rememberStickerRemovals(ctx, tx, removed, "管理员删除"); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		l.cleanupEvictedStickers(ctx, removed)
		return nil
	}
	tags := sticker.ParseTags(tag)
	var desc *string
	if len(description) > 0 {
		v := sticker.Bound(description[0], 500)
		desc = &v
	}
	_, err = tx.Exec(ctx, `UPDATE qq_media_items SET tag=$2,tags=$3,description=coalesce($4,description),
 state=CASE WHEN is_manual AND coalesce(platform_ref->>'type','')<>'image' OR face_id IS NOT NULL OR platform_ref->>'type'='mface' THEN 'ready' ELSE state END,
 revision=revision+1,vision_state=CASE WHEN vision_state='running' THEN 'queued' ELSE vision_state END,vision_until=NULL WHERE id=$1`, id, tags[0], tags, desc)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func stickerPixels(raw []byte) ([]byte, error) {
	return stickerPixelsContext(context.Background(), raw)
}

func stickerPixelsContext(ctx context.Context, raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > MaxStickerBytes {
		return nil, ErrSticker
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg" && format != "gif") || config.Width <= 0 || config.Height <= 0 || config.Width > 16_000_000/config.Height {
		return nil, ErrSticker
	}
	release, err := acquireImageDecode(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if format == "gif" {
		if !gifWithinBudget(raw) {
			return nil, ErrSticker
		}
		animation, err := gif.DecodeAll(bytes.NewReader(raw))
		if err != nil {
			return nil, ErrSticker
		}
		clean := cappedImageBuffer{limit: MaxStickerBytes}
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
	clean := cappedImageBuffer{limit: MaxStickerBytes}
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
	frames, pixels := 0, int64(0)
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
			pixels += int64(width) * int64(height)
			if width <= 0 || height <= 0 || frames > 384 || pixels > 64_000_000 {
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

func (s *QQStore) collectStickers(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string) error {
	if m.Anonymous || (m.Kind != "dm" && m.Kind != "group") {
		return nil
	}
	if len(stickerCandidates(m.Segments, 1)) == 0 {
		return nil
	}
	var collect bool
	var collectAvatar bool
	var maxPerMessage int
	if err := tx.QueryRow(ctx, `SELECT ((auto_collect AND `+dailyAutoStickerCount+`<daily_auto_limit) OR ((SELECT avatar_enabled FROM profile_config) AND `+dailyChatAvatarCount+`<16)) AND (CASE WHEN $3='dm' THEN true ELSE EXISTS(SELECT FROM qq_group_activity WHERE thread_id=$2 AND score>=60 AND (muted_until IS NULL OR muted_until<=now())) END),max_per_message,((SELECT avatar_enabled FROM profile_config) AND `+dailyChatAvatarCount+`<16) FROM sticker_global_config`, s.SourceID, thread, m.Kind).Scan(&collect, &maxPerMessage, &collectAvatar); err != nil || !collect {
		return err
	}
	for _, candidate := range stickerCandidates(m.Segments, maxPerMessage) {
		key, ref := candidate.key, candidate.ref
		rejected, err := stickerOriginKnown(ctx, tx, s.SourceID, key)
		if err != nil {
			return err
		}
		if rejected {
			if !collectAvatar || ref.Type != "image" {
				continue
			}
			var ready bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_items WHERE source_id=$1 AND thread_id IS NULL AND state='ready' AND origin_asset_key=$2)`, s.SourceID, key).Scan(&ready); err != nil {
				return err
			}
			if ready {
				continue
			}
		}
		if _, err := s.saveStickerReference(ctx, tx, event, thread, key, ref, ""); err != nil {
			return err
		}
	}
	return nil
}

func (s *QQStore) saveStickerReference(ctx context.Context, tx pgx.Tx, event, thread, key string, ref qq.Segment, tag string, description ...string) (bool, error) {
	var face string
	var desc *string
	if len(description) > 0 {
		value := sticker.Bound(description[0], 500)
		desc = &value
	}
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
		INSERT INTO qq_media_items(source_id,thread_id,asset_key,face_id,platform_ref,tag,tags,description,state,is_manual,taste_score,origin_asset_key)
		SELECT $1,$2,$3,nullif($4,''),$5::jsonb,$6,$8,coalesce($9,''),CASE WHEN $6='' OR $5::jsonb->>'type'='image' THEN 'pending' ELSE 'ready' END,$6<>'',CASE WHEN $6<>'' THEN 10 ELSE 0 END,$3
		WHERE ($6<>'' OR NOT EXISTS(SELECT FROM qq_media_rejected WHERE source_id=$1 AND asset_key=$3 AND rejected_at>now()-interval '30 days') OR ($5::jsonb->>'type'='image' AND (SELECT avatar_enabled FROM profile_config)))
		 AND (EXISTS(SELECT FROM qq_media_items WHERE source_id=$1 AND thread_id=$2 AND asset_key=$3)
		   OR (SELECT count(*) FROM qq_media_items WHERE thread_id=$2)<128)
		ON CONFLICT(source_id,thread_id,asset_key) DO UPDATE SET
		is_manual=qq_media_items.is_manual OR excluded.is_manual,
		tag=CASE WHEN $6='' THEN qq_media_items.tag ELSE $6 END,
 tags=CASE WHEN $6='' THEN qq_media_items.tags ELSE $8 END,
 description=coalesce($9,qq_media_items.description),
 vision_state=CASE WHEN $6<>'' AND qq_media_items.vision_state='running' THEN 'queued' ELSE qq_media_items.vision_state END,
 vision_until=CASE WHEN $6<>'' AND qq_media_items.vision_state='running' THEN NULL ELSE qq_media_items.vision_until END,
		state=CASE WHEN $6='' OR qq_media_items.platform_ref->>'type'='image' THEN qq_media_items.state ELSE 'ready' END,
		revision=qq_media_items.revision+CASE WHEN $6='' OR qq_media_items.tag=$6 THEN 0 ELSE 1 END,
		platform_ref=CASE WHEN qq_media_items.platform_ref IS NULL THEN NULL ELSE excluded.platform_ref END,
		capture_attempts=CASE WHEN qq_media_items.capture_attempts>=3 AND ($6<>'' OR qq_media_items.platform_ref IS DISTINCT FROM excluded.platform_ref) THEN 0 ELSE qq_media_items.capture_attempts END
		WHERE qq_media_items.state<>'revoked' RETURNING id
	), evidence AS (INSERT INTO qq_media_origins(media_id,event_id) SELECT id,$7 FROM item ON CONFLICT DO NOTHING)
	SELECT EXISTS(SELECT FROM item)`, s.SourceID, thread, key, face, platform, tag, event, sticker.ParseTags(tag), desc).Scan(&saved)
	return saved, err
}

func (s *QQStore) bookmarkSticker(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, tag string) error {
	reply := func(body string) error { return s.participationReply(ctx, tx, m, event, thread, body) }
	var description []string
	var desc *string
	if labels, body, ok := strings.Cut(tag, "|"); ok {
		tag = strings.TrimSpace(labels)
		value := sticker.Bound(body, 500)
		description = []string{value}
		desc = &value
	}
	if !validStickerTag(tag) || m.ReplyID == "" {
		return reply("请引用同会话的表情或图片，标签可用空格或逗号分隔。")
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
			saved, err := s.saveStickerReference(ctx, tx, origin, thread, key, ref, tag, description...)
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
			tagged AS(UPDATE qq_media_items SET is_manual=true,tag=$4,tags=$5,description=coalesce($6,description),revision=revision+1,
 vision_state=CASE WHEN vision_state='running' THEN 'queued' ELSE vision_state END,vision_until=NULL FROM picked WHERE qq_media_items.id=picked.id RETURNING 1)
			SELECT EXISTS(SELECT FROM tagged)`, s.SourceID, thread, origin, tag, sticker.ParseTags(tag), desc).Scan(&saved); err != nil {
			return err
		}
		if saved {
			return reply("已更新收藏标签。")
		}
	}
	return reply("没有找到同会话中可收藏的表情或图片。")
}

func (s *QQStore) chooseStickerByQuery(ctx context.Context, tx pgx.Tx, t *Turn, query string, pureSticker, userSentSticker bool) (id, version int64, err error) {
	if query == "" {
		return
	}
	var user string
	var segments []qq.Segment
	if err = tx.QueryRow(ctx, `SELECT text_body,segments FROM qq_messages WHERE event_id=$1`, t.Event).Scan(&user, &segments); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return
	}
	userSentSticker = userSentSticker || stickerCount(segments) > 0
	words := stickerKeywords(query)
	var tags []string
	var backend string
	err = tx.QueryRow(ctx, `SELECT m.id,m.revision,m.tags,m.storage_backend FROM qq_media_items m
 WHERE m.source_id=$1 AND (m.thread_id IS NULL OR m.thread_id=$2) AND m.state='ready' AND coalesce(m.platform_ref->>'type','')<>'image'
 AND (EXISTS(SELECT FROM unnest(m.tags) tag CROSS JOIN unnest($6::text[]) word WHERE strpos(lower(tag),word)>0 OR strpos(word,lower(tag))>0) OR EXISTS(SELECT FROM unnest($6::text[]) word WHERE strpos(lower(m.description),word)>0) OR m.taste_score>=6)
 AND (SELECT auto_send FROM sticker_global_config)
 AND NOT EXISTS(SELECT FROM qq_media_scopes scope WHERE scope.thread_id=$2 AND NOT scope.send)
 AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=$3 AND r.media_optout)
 AND (m.asset_key LIKE 'sha:%' OR m.asset_key LIKE 'surf:%' OR EXISTS(SELECT FROM qq_media_origins o WHERE o.media_id=m.id AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=o.event_id)))
 AND ($5 OR NOT EXISTS(SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.thread_id=$2 AND (a.qq_media_id IS NOT NULL OR a.qq_media_attached)
   AND a.created_at>now()-interval '35 seconds' AND o.status IN ('pending','sending','confirmed','unknown','needs_attention')))
 ORDER BY CASE WHEN $4=ANY(m.tags) THEN 0 WHEN EXISTS(SELECT FROM unnest(m.tags) tag CROSS JOIN unnest($6::text[]) word WHERE strpos(lower(tag),word)>0 OR strpos(word,lower(tag))>0) THEN 1 WHEN EXISTS(SELECT FROM unnest($6::text[]) word WHERE strpos(lower(m.description),word)>0) THEN 2 ELSE 3 END,
 (m.last_used_at>now()-interval '10 minutes') ASC NULLS FIRST,random() LIMIT 1`, s.SourceID, t.Thread, t.Message.Actor, query, stickerSkipsCooldown(pureSticker, user, userSentSticker), words).Scan(&id, &version, &tags, &backend)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	if err == nil && id > 0 {
		slog.InfoContext(ctx, "聊天表情已选中", "query", query, "id", id, "tags", tags, "storage_backend", backend)
	} else if err == nil {
		slog.InfoContext(ctx, "聊天表情未命中可用素材", "query", query)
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
	var face, hash, backend, key string
	err := s.Pool.QueryRow(ctx, `SELECT b.body,COALESCE(m.face_id,''),COALESCE(b.sha256,''),m.platform_ref,m.storage_backend,m.storage_key FROM qq_media_items m
      LEFT JOIN qq_media_blobs b ON b.sha256=m.blob_sha
      WHERE m.id=$1 AND m.revision=$2 AND m.source_id=$4 AND m.state='ready' AND (m.thread_id IS NULL OR m.thread_id=$3)
      AND (SELECT auto_send FROM sticker_global_config)
 AND NOT EXISTS(SELECT FROM qq_media_scopes scope WHERE scope.thread_id=$3 AND NOT scope.send)
      AND NOT EXISTS(SELECT 1 FROM events e JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
        WHERE e.id=$5 AND r.media_optout)
      AND (m.asset_key LIKE 'sha:%' OR m.asset_key LIKE 'surf:%' OR EXISTS(SELECT 1 FROM qq_media_origins r WHERE r.media_id=m.id
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=r.event_id)))`,
		d.MediaID, d.MediaVersion, d.ThreadID, s.SourceID, d.EventID).Scan(&raw, &face, &hash, &platform, &backend, &key)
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
	if backend == "seaweedfs" && key != "" {
		if s.Blobs == nil || s.Blobs.Backend() != "seaweedfs" {
			return nil, nil
		}
		return json.Marshal(qq.Segment{Type: "image", Data: map[string]string{"file": s.Blobs.NapCatURL(key)}})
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

func (s *QQStore) ClaimStickerVision(ctx context.Context, lease ...time.Duration) (*StickerVision, error) {
	leaseDur := 180 * time.Second
	if len(lease) > 0 && lease[0] > 0 {
		leaseDur = max(leaseDur, lease[0])
	}
	job := &StickerVision{}
	var backend, key string
	err := s.Pool.QueryRow(ctx, `WITH abandoned AS(UPDATE qq_media_items SET vision_state='failed',vision_until=NULL WHERE source_id=$1 AND vision_state='running' AND vision_until<=now()),
 candidate AS(SELECT id FROM qq_media_items WHERE source_id=$1 AND state IN ('ready','pending') AND vision_state='queued' AND (blob_sha IS NOT NULL OR storage_key<>'') ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE qq_media_items m SET vision_state='running',vision_until=now()+make_interval(secs=>$2) FROM candidate c WHERE m.id=c.id
 RETURNING m.id,m.revision,m.storage_backend,CASE WHEN m.storage_backend='pg' THEN m.blob_sha ELSE m.storage_key END`, s.SourceID, leaseDur.Seconds()).Scan(&job.ID, &job.Revision, &backend, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := getStickerBlob(ctx, s.Pool, s.Blobs, backend, key)
	if err != nil {
		_ = s.CompleteStickerVision(ctx, job, "", err)
		return nil, err
	}
	job.Data, err = stickerVisionData(ctx, raw)
	if err != nil {
		_ = s.CompleteStickerVision(ctx, job, "", err)
		return nil, err
	}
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
	vision, parseErr := sticker.ParseVision(label)
	if callErr != nil || parseErr != nil {
		reason := "视觉返回 JSON 无效"
		if callErr != nil {
			reason = "视觉模型调用失败"
		}
		slog.WarnContext(ctx, "表情视觉打标失败", "id", job.ID, "reason", reason)
		_, err := s.Pool.Exec(ctx, `UPDATE qq_media_items SET vision_state='failed',vision_until=NULL WHERE id=$1 AND revision=$2 AND source_id=$3 AND vision_state='running'`, job.ID, job.Revision, s.SourceID)
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var minimum, capacity int
	if err = tx.QueryRow(ctx, `SELECT min_taste_score,max_items FROM sticker_global_config FOR UPDATE`).Scan(&minimum, &capacity); err != nil {
		return err
	}
	var description string
	var manual bool
	var existingTags []string
	err = tx.QueryRow(ctx, `SELECT tags,description,is_manual FROM qq_media_items
 WHERE id=$1 AND revision=$2 AND source_id=$3 AND state IN ('ready','pending') AND vision_state='running' AND vision_until>now() FOR UPDATE`, job.ID, job.Revision, s.SourceID).Scan(&existingTags, &description, &manual)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	tags := sticker.ParseTags(strings.Join(append(existingTags, vision.Tags...), " "))
	if description != "" {
		vision.Description = description
	}
	tag := ""
	if len(tags) > 0 {
		tag = tags[0]
	}
	accepted := manual || (vision.IsMeme && vision.TasteScore >= minimum)
	if !accepted {
		removed, err := deleteStickers(ctx, tx, []int64{job.ID}, true)
		if err != nil {
			return err
		}
		if err = rememberStickerRemovals(ctx, tx, removed, vision.TasteReason); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		slog.InfoContext(ctx, "表情自动收录未通过品味筛选", "id", job.ID, "is_meme", vision.IsMeme, "taste_score", vision.TasteScore, "min_taste_score", minimum, "reason", vision.TasteReason)
		(Library{Pool: s.Pool, Blobs: s.Blobs}).cleanupEvictedStickers(ctx, removed)
		return nil
	}
	_, err = tx.Exec(ctx, `UPDATE qq_media_items SET vision_state='done',vision_until=NULL,vision_suggestion=$4,
 tag=$4,tags=$5,description=$6,state='ready',taste_score=$7,taste_reason=$8,last_reviewed_at=now(),
 asset_key=CASE WHEN thread_id IS NOT NULL THEN asset_key||':pool:'||id::text ELSE asset_key END,
 thread_id=NULL,revision=revision+CASE WHEN is_manual THEN 0 ELSE 1 END WHERE id=$1 AND revision=$2 AND source_id=$3`, job.ID, job.Revision, s.SourceID, tag, tags, vision.Description, vision.TasteScore, vision.TasteReason)
	if err != nil {
		return err
	}
	var evicted []stickerRemoval
	if accepted && !manual {
		evicted, err = evictStickers(ctx, tx, capacity)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	slog.InfoContext(ctx, "表情视觉打标完成", "id", job.ID, "is_meme", vision.IsMeme, "tags", tags)
	if accepted && len(evicted) > 0 {
		slog.InfoContext(ctx, "表情库达到容量上限，已淘汰低频旧图", "count", len(evicted), "max_items", capacity)
	}
	(Library{Pool: s.Pool, Account: s.Account, Blobs: s.Blobs}).cleanupEvictedStickers(ctx, evicted)
	return nil
}

func (l Library) StickerPreview(ctx context.Context, id int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var backend, key string
	err := l.Pool.QueryRow(ctx, `SELECT m.storage_backend,CASE WHEN m.storage_backend='pg' THEN coalesce(m.blob_sha,'') ELSE m.storage_key END FROM qq_media_items m JOIN sources s ON s.id=m.source_id WHERE m.id=$1 AND s.account_id=$2 AND s.kind='qq_onebot11' AND m.state<>'revoked'`, id, l.Account).Scan(&backend, &key)
	if err != nil {
		return nil, err
	}
	return getStickerBlob(ctx, l.Pool, l.Blobs, backend, key)
}
