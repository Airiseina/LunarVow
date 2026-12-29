package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store shares the application's pool. Callers supply the operation deadline.
type Store struct{ Pool *pgxpool.Pool }

type GatewayPlatform struct {
	TokenHash              string                  `json:"-"` // populated only during token authentication
	ID                     string                  `json:"id"`
	SourceID               string                  `json:"source_id"`
	Platform               string                  `json:"platform"`
	Protocol               string                  `json:"protocol"`
	AccountID              string                  `json:"account_id"`
	DisplayName            string                  `json:"display_name"`
	Enabled                bool                    `json:"enabled"`
	AdvertisedCapabilities []string                `json:"advertised_capabilities"`
	GrantedCapabilities    []string                `json:"granted_capabilities"`
	BrowseSchema           json.RawMessage         `json:"browse_schema"`
	StoreID                string                  `json:"store_id"`
	CheckpointRevision     int64                   `json:"checkpoint_revision"`
	BaselineAt             *time.Time              `json:"baseline_at"`
	Online                 bool                    `json:"online"`
	LastSeenAt             *time.Time              `json:"last_seen_at"`
	HealthJSON             json.RawMessage         `json:"health_json"`
	CreatedAt              time.Time               `json:"created_at"`
	UpdatedAt              time.Time               `json:"updated_at"`
	Settings               GatewayPlatformSettings `json:"settings"`
}

type GatewayPlatformSettings struct {
	VideoForwardTarget    string          `json:"video_forward_target"`
	MaxConcurrentTurns    int             `json:"max_concurrent_turns"`
	DMEnabled             bool            `json:"dm_enabled"`
	DMReplyMaxChars       int             `json:"dm_reply_max_chars"`
	BrowseEnabled         bool            `json:"browse_enabled"`
	BrowseRunsPerDay      int             `json:"browse_runs_per_day"`
	BrowseIntervalMinutes int             `json:"browse_interval_minutes"`
	BrowseItemsPerRun     int             `json:"browse_items_per_run"`
	WindowStartHour       int             `json:"window_start_hour"`
	WindowEndHour         int             `json:"window_end_hour"`
	BrowseOptions         json.RawMessage `json:"browse_options"`
	NextBrowseAt          *time.Time      `json:"next_browse_at"`
	LastBrowseAt          *time.Time      `json:"last_browse_at"`
	LastBrowseStatus      string          `json:"last_browse_status"`
}

func (p GatewayPlatform) HasCapability(name string) bool {
	return p.Enabled && slices.Contains(p.GrantedCapabilities, name) && slices.Contains(p.AdvertisedCapabilities, name)
}

func GatewayTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func GatewayThreadKey(platform, account, peer string) string {
	return strings.TrimSuffix(platform, "_im") + "_im:" + account + ":dm:" + peer
}

const platformProjection = `(to_jsonb(p)-'token_hash') || jsonb_build_object('settings',to_jsonb(c))
 FROM gateway_platforms p JOIN gateway_platform_settings c USING(source_id) `
const platformSQL = "SELECT " + platformProjection

func (s *Store) CreateGatewayPlatform(ctx context.Context, p GatewayPlatform, token string) (GatewayPlatform, error) {
	platform := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(p.Platform)), "_im")
	if platform == "" || strings.Contains(platform, ":") || strings.TrimSpace(p.AccountID) == "" || strings.Contains(p.AccountID, ":") || strings.TrimSpace(token) == "" {
		return GatewayPlatform{}, InputError("invalid gateway platform, account or token")
	}
	var result GatewayPlatform
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var source string
		if err := tx.QueryRow(ctx, `INSERT INTO sources(kind,account_id) VALUES($1,$2) RETURNING id::text`, platform+"_im", p.AccountID).Scan(&source); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO gateway_platforms(source_id,platform,protocol,account_id,display_name,token_hash)
VALUES($1,$2,$3,$4,$5,$6)`, source, platform, p.Protocol, p.AccountID, p.DisplayName, GatewayTokenHash(token)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO gateway_platform_settings(source_id) VALUES($1)`, source); err != nil {
			return err
		}
		return tx.QueryRow(ctx, platformSQL+"WHERE p.source_id=$1", source).Scan(&result)
	})
	return result, err
}

func (s *Store) GetGatewayPlatformByID(ctx context.Context, id string) (p GatewayPlatform, err error) {
	err = s.Pool.QueryRow(ctx, platformSQL+"WHERE p.id=$1", id).Scan(&p)
	return
}
func (s *Store) GetGatewayPlatformBySourceID(ctx context.Context, id string) (p GatewayPlatform, err error) {
	err = s.Pool.QueryRow(ctx, platformSQL+"WHERE p.source_id=$1", id).Scan(&p)
	return
}
func (s *Store) LookupGatewayPlatformByTokenHash(ctx context.Context, hash string) (p GatewayPlatform, err error) {
	var digest string
	err = s.Pool.QueryRow(ctx, "SELECT p.token_hash, "+platformProjection+"WHERE p.token_hash=$1", hash).Scan(&digest, &p)
	p.TokenHash = digest
	return
}
func (s *Store) listPlatforms(ctx context.Context, clause string) ([]GatewayPlatform, error) {
	rows, err := s.Pool.Query(ctx, platformSQL+clause)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[GatewayPlatform])
}
func (s *Store) ListGatewayPlatforms(ctx context.Context) ([]GatewayPlatform, error) {
	return s.listPlatforms(ctx, "ORDER BY p.created_at,p.id")
}

// The scheduler checks the negotiated browse capability and circuit before RPC.
func (s *Store) ListDueGatewayBrowses(ctx context.Context) ([]GatewayPlatform, error) {
	return s.listPlatforms(ctx, `WHERE p.enabled AND c.browse_enabled
AND (c.next_browse_at IS NULL OR c.next_browse_at<=now())
ORDER BY c.next_browse_at NULLS FIRST,p.id`)
}

func (s *Store) gatewayUpdate(ctx context.Context, sql string, args ...any) error {
	tag, err := s.Pool.Exec(ctx, sql, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}
func (s *Store) RotateGatewayPlatformToken(ctx context.Context, id, token string) error {
	if strings.TrimSpace(token) == "" {
		return InputError("empty gateway token")
	}
	return s.gatewayUpdate(ctx, `UPDATE gateway_platforms SET token_hash=$2,online=false,updated_at=now() WHERE id=$1`, id, GatewayTokenHash(token))
}
func (s *Store) UpdateGatewayPlatformGrants(ctx context.Context, id string, grants []string, enabled bool) error {
	return s.gatewayUpdate(ctx, `WITH changed AS (
UPDATE gateway_platforms SET granted_capabilities=coalesce($2,'{}'::text[]),enabled=$3,online=online AND $3,updated_at=now()
WHERE id=$1 RETURNING source_id)
UPDATE sources SET enabled=$3 FROM changed WHERE id=changed.source_id`, id, grants, enabled)
}
func (s *Store) DisableGatewayPlatform(ctx context.Context, id string) error {
	return s.gatewayUpdate(ctx, `WITH changed AS (
UPDATE gateway_platforms SET enabled=false,online=false,token_hash=gen_random_uuid()::text,updated_at=now()
WHERE id=$1 RETURNING source_id)
UPDATE sources SET enabled=false FROM changed WHERE id=changed.source_id`, id)
}

// RecordGatewayHandshake accepts the checkpoint selected after protocol negotiation.
func (s *Store) RecordGatewayHandshake(ctx context.Context, p GatewayPlatform) error {
	return s.gatewayUpdate(ctx, `UPDATE gateway_platforms SET display_name=coalesce(nullif(display_name,''),$2),
advertised_capabilities=coalesce($3,'{}'::text[]),browse_schema=coalesce($4,'[]'::jsonb),
online=true,last_seen_at=now(),health_json=coalesce($5,'{}'::jsonb),store_id=nullif($6,'')::uuid,
checkpoint_revision=$7,baseline_at=$8,updated_at=now() WHERE source_id=$1 AND enabled`,
		p.SourceID, p.DisplayName, p.AdvertisedCapabilities, p.BrowseSchema, p.HealthJSON, p.StoreID, p.CheckpointRevision, p.BaselineAt)
}
func (s *Store) UpdateGatewayPresence(ctx context.Context, source string, online bool, health json.RawMessage) error {
	return s.gatewayUpdate(ctx, `UPDATE gateway_platforms SET online=$2,last_seen_at=now(),health_json=coalesce($3,health_json),updated_at=now()
WHERE source_id=$1 AND (enabled OR NOT $2)`, source, online, health)
}

func (s *Store) UpdateGatewayPlatformSettings(ctx context.Context, source string, c GatewayPlatformSettings, name *string) error {
	return s.gatewayUpdate(ctx, `WITH changed AS (UPDATE gateway_platform_settings SET
video_forward_target=coalesce(nullif($13,''),video_forward_target),
max_concurrent_turns=coalesce(nullif($14,0),max_concurrent_turns),dm_enabled=$2,dm_reply_max_chars=$3,
browse_enabled=$4,browse_runs_per_day=$5,browse_interval_minutes=$6,browse_items_per_run=$7,
window_start_hour=$8,window_end_hour=$9,browse_options=coalesce($10,'{}'::jsonb),
next_browse_at=CASE WHEN NOT $4 THEN NULL WHEN NOT browse_enabled OR
(browse_runs_per_day,browse_interval_minutes,window_start_hour,window_end_hour)<>($5,$6,$8,$9)
THEN coalesce($11,now()) ELSE next_browse_at END,updated_at=now() WHERE source_id=$1 RETURNING source_id)
UPDATE gateway_platforms SET display_name=coalesce($12,display_name),updated_at=now()
FROM changed WHERE gateway_platforms.source_id=changed.source_id`,
		source, c.DMEnabled, c.DMReplyMaxChars, c.BrowseEnabled, c.BrowseRunsPerDay, c.BrowseIntervalMinutes, c.BrowseItemsPerRun, c.WindowStartHour, c.WindowEndHour, c.BrowseOptions, c.NextBrowseAt, name, c.VideoForwardTarget, c.MaxConcurrentTurns)
}
func (s *Store) RecordGatewayBrowseRun(ctx context.Context, source, status string, next time.Time) error {
	return s.gatewayUpdate(ctx, `UPDATE gateway_platform_settings SET last_browse_at=now(),last_browse_status=$2,next_browse_at=$3,updated_at=now() WHERE source_id=$1`, source, status, next)
}

// The feed belongs to the consuming bot's source so the existing digest queue
// and public bot_self memory share the same scope. Namespace keys by producer.
func (s *Store) EnqueueGatewayLifeFeed(ctx context.Context, source string, f LifeFeed) (int64, bool, error) {
	canonical := CanonicalFeedURL(f.URL)
	key := f.IdempotencyKey
	if key == "" {
		key = canonical
	}
	if key == "" {
		return 0, false, InputError("gateway feed requires URL or idempotency key")
	}
	key = source + ":" + key
	if f.SourceID == "" {
		f.SourceID = source
	}
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO bot_life_feeds(source_id,origin,idempotency_key,kind,title,url,raw_text,raw_meta,images,occurred_at,canonical_url,video_bvid,video_aid,trigger_event)
VALUES($1,'gateway',$2,$3,$4,$5,$6,coalesce($7,'{}'::jsonb),$13,$8,$9,$10,$11,$12) ON CONFLICT DO NOTHING RETURNING id`,
		f.SourceID, key, f.Kind, f.Title, f.URL, f.Text, f.Meta, f.OccurredAt, canonical, f.VideoBVID, f.VideoAID, f.TriggerEvent, surfImages(f.Images)).Scan(&id)
	duplicate := errors.Is(err, pgx.ErrNoRows)
	if duplicate {
		err = s.Pool.QueryRow(ctx, `SELECT id FROM bot_life_feeds WHERE source_id=$1 AND
((origin='gateway' AND idempotency_key=$2) OR (canonical_url=$3 AND $3<>'')) ORDER BY id LIMIT 1`, f.SourceID, key, canonical).Scan(&id)
	}
	return id, duplicate, err
}

type GatewayResumePoint struct {
	PeerID          string  `json:"peer_id"`
	Watermark       string  `json:"watermark"`
	Anchor          string  `json:"anchor"`
	LastBlockSeq    *string `json:"last_block_seq"`
	LastConsumedSeq *string `json:"last_consumed_seq"`
	PrivacyDenied   bool    `json:"privacy_denied"`
	Unresolved      bool    `json:"unresolved"`
}

func (s *Store) LoadGatewayResumePoints(ctx context.Context, source string) ([]GatewayResumePoint, error) {
	rows, err := s.Pool.Query(ctx, `WITH latest AS (
 SELECT DISTINCT ON (peer_id) peer_id,top_seq,coverage FROM channel_windows
 WHERE source_id=$1 AND coverage<>'open' ORDER BY peer_id,updated_at DESC)
SELECT peer_id,coalesce(top_seq,'0'),CASE WHEN coverage='complete' THEN 'complete' ELSE 'new_segment' END,
 last_block_seq,last_consumed_seq,coalesce(privacy_denied,false),unresolved_action_id IS NOT NULL
 FROM latest FULL JOIN (SELECT * FROM channel_send_state WHERE source_id=$1) st USING(peer_id) ORDER BY peer_id`, source)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[GatewayResumePoint])
}

type ChannelInboxEvent struct {
	SourceID, WireEventID, PeerID, Seq, Kind                                 string
	WindowID                                                                 *string
	Ordinal                                                                  int64
	PlatformMessageID, TargetMessageID, SenderName, MsgType, Text, TimeTrust string
	Attachments                                                              json.RawMessage
	PlatformAt                                                               *time.Time
	Filtered                                                                 bool
}

type ChannelInboxResult struct {
	Candidate                           ChannelInboxEvent
	Disposition, EventID, ThreadID, Seq string
	ReceivedThrough                     int64
	OutOfOrder                          bool
}

type ChannelWindowEnd struct {
	SourceID, WindowID, PeerID, OldAnchor, TopSeq, CoveredTo, Coverage, GapReason string
	RecordCount                                                                   int64
	BaselineAt                                                                    *time.Time
}

func lockChannelWindow(ctx context.Context, tx pgx.Tx, source, window, peer string) (through int64, coverage string, err error) {
	_, err = tx.Exec(ctx, `INSERT INTO channel_windows(source_id,window_id,peer_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, source, window, peer)
	if err != nil {
		return
	}
	err = tx.QueryRow(ctx, `SELECT received_through,coverage FROM channel_windows
WHERE source_id=$1 AND window_id=$2 AND peer_id=$3 FOR UPDATE`, source, window, peer).Scan(&through, &coverage)
	return
}

func (s *Store) RecordChannelInboxEvent(ctx context.Context, e ChannelInboxEvent) (ChannelInboxResult, error) {
	var r ChannelInboxResult
	if e.Seq == "" {
		e.Seq = "0"
	}
	r.Disposition = "stored"
	if e.Filtered {
		r.Disposition = "filtered"
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var coverage string
		if e.WindowID != nil {
			var err error
			r.ReceivedThrough, coverage, err = lockChannelWindow(ctx, tx, e.SourceID, *e.WindowID, e.PeerID)
			if err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO channel_inbox(source_id,wire_event_id,window_id,peer_id,seq,kind,disposition)
VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, e.SourceID, e.WireEventID, e.WindowID, e.PeerID, e.Seq, e.Kind, r.Disposition)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			r.Disposition = "duplicate"
			return tx.QueryRow(ctx, `SELECT coalesce(i.event_id::text,''),coalesce(ev.thread_id::text,'')
 FROM channel_inbox i LEFT JOIN events ev ON ev.id=i.event_id
 WHERE i.source_id=$1 AND i.wire_event_id=$2 AND i.peer_id=$3 AND i.window_id IS NOT DISTINCT FROM $4`,
				e.SourceID, e.WireEventID, e.PeerID, e.WindowID).Scan(&r.EventID, &r.ThreadID)
		}
		if e.WindowID != nil {
			if coverage != "open" || e.Ordinal != r.ReceivedThrough+1 {
				return errChannelOrder
			}
			_, err = tx.Exec(ctx, `UPDATE channel_windows SET received_through=$3,updated_at=now() WHERE source_id=$1 AND window_id=$2`, e.SourceID, e.WindowID, e.Ordinal)
			if err != nil {
				return err
			}
			r.ReceivedThrough = e.Ordinal
		}
		switch e.Kind {
		case "dm.revoked":
			_, err = tx.Exec(ctx, `UPDATE channel_messages SET revoked=true WHERE source_id=$1 AND peer_id=$2 AND platform_message_id=$3 AND $3<>''`, e.SourceID, e.PeerID, e.TargetMessageID)
			return err
		case "dm.self_observed":
			_, err = tx.Exec(ctx, `INSERT INTO channel_send_state(source_id,peer_id,last_consumed_seq) VALUES($1,$2,$3)
 ON CONFLICT(source_id,peer_id) DO UPDATE SET last_consumed_seq=excluded.last_consumed_seq,updated_at=now()
 WHERE channel_send_state.last_consumed_seq IS NULL OR
 (length(channel_send_state.last_consumed_seq),channel_send_state.last_consumed_seq)<(length(excluded.last_consumed_seq),excluded.last_consumed_seq)`, e.SourceID, e.PeerID, e.Seq)
			return err
		case "dm.message", "im.message":
			if e.Filtered {
				return nil
			}
			return projectChannelMessage(ctx, tx, e, &r)
		default:
			return InputError("unknown channel event")
		}
	})
	if errors.Is(err, errChannelOrder) {
		return ChannelInboxResult{OutOfOrder: true, ReceivedThrough: r.ReceivedThrough}, nil
	}
	if err != nil {
		return ChannelInboxResult{}, err
	}
	return r, nil
}

var errChannelOrder = errors.New("channel window ordinal mismatch")

func projectChannelMessage(ctx context.Context, tx pgx.Tx, e ChannelInboxEvent, r *ChannelInboxResult) error {
	var platform, account string
	if err := tx.QueryRow(ctx, `SELECT platform,account_id FROM gateway_platforms WHERE source_id=$1`, e.SourceID).Scan(&platform, &account); err != nil {
		return err
	}
	key := GatewayThreadKey(platform, account, e.PeerID)
	var seq int64
	err := tx.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id,next_seq) VALUES($1,'gateway_dm',$1,2)
 ON CONFLICT(logical_key) DO UPDATE SET next_seq=threads.next_seq+1 RETURNING id::text,next_seq-1`, key).Scan(&r.ThreadID, &seq)
	if err != nil {
		return err
	}
	// channel.v1 has no wire sequence. Use the transactional thread order
	// for the same consumption and reply fences as sequenced clients.
	if e.Kind == "im.message" {
		e.Seq = strconv.FormatInt(seq, 10)
		r.Seq = e.Seq
		if _, err = tx.Exec(ctx, `UPDATE channel_inbox SET seq=$3 WHERE source_id=$1 AND wire_event_id=$2`, e.SourceID, e.WireEventID, e.Seq); err != nil {
			return err
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO events(source_id,dedup_key,thread_id,seq,kind,actor_id,occurred_at)
VALUES($1,$2,$3,$4,'gateway_dm',$5,coalesce($6,now())) RETURNING id::text`, e.SourceID, e.WireEventID, r.ThreadID, seq, key, e.PlatformAt).Scan(&r.EventID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO channel_messages(event_id,source_id,platform_message_id,seq,peer_id,sender_name,msg_type,text_body,attachments,platform_at,time_trust)
VALUES($1,$2,$3,$4,$5,$6,coalesce(nullif($7,''),'text'),$8,coalesce($9,'[]'::jsonb),$10,coalesce(nullif($11,''),'platform'))`,
		r.EventID, e.SourceID, e.PlatformMessageID, e.Seq, e.PeerID, e.SenderName, e.MsgType, e.Text, e.Attachments, e.PlatformAt, e.TimeTrust)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE channel_inbox SET event_id=$3 WHERE source_id=$1 AND wire_event_id=$2`, e.SourceID, e.WireEventID, r.EventID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO channel_send_state(source_id,peer_id,last_in_seq) VALUES($1,$2,$3)
 ON CONFLICT(source_id,peer_id) DO UPDATE SET last_in_seq=excluded.last_in_seq,updated_at=now()`, e.SourceID, e.PeerID, e.Seq)
	if err == nil && e.Kind == "im.message" {
		return enqueueGatewayTurn(ctx, tx, r.EventID)
	}
	return err
}

// Empty windows are valid. Replaying a committed window end never schedules another reply.
func (s *Store) CloseChannelWindow(ctx context.Context, w ChannelWindowEnd) (ChannelInboxResult, error) {
	var r ChannelInboxResult
	if w.Coverage != "complete" && w.Coverage != "partial" {
		return r, InputError("invalid window coverage")
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		through, coverage, err := lockChannelWindow(ctx, tx, w.SourceID, w.WindowID, w.PeerID)
		if err != nil {
			return err
		}
		r.ReceivedThrough = through
		if through != w.RecordCount {
			return errChannelOrder
		}
		if coverage != "open" {
			r.Disposition = "duplicate"
			return nil
		}
		r.Disposition = "stored"
		_, err = tx.Exec(ctx, `UPDATE channel_windows SET old_anchor=$3,top_seq=$4,covered_to=$5,expected_count=$6,
coverage=$7,gap_reason=nullif($8,''),baseline_at=$9,updated_at=now() WHERE source_id=$1 AND window_id=$2`,
			w.SourceID, w.WindowID, w.OldAnchor, w.TopSeq, w.CoveredTo, w.RecordCount, w.Coverage, w.GapReason, w.BaselineAt)
		if err != nil || w.Coverage != "complete" {
			return err
		}
		c := &r.Candidate
		err = tx.QueryRow(ctx, `SELECT m.event_id::text,e.thread_id::text,i.wire_event_id,m.seq,m.platform_message_id,
 m.sender_name,m.msg_type,m.text_body,m.attachments,m.platform_at,
 (SELECT count(*) FROM channel_inbox x WHERE x.source_id=i.source_id AND x.window_id=i.window_id AND x.created_at<=i.created_at)
 FROM channel_inbox i
 JOIN channel_messages m ON m.event_id=i.event_id AND m.source_id=i.source_id
 JOIN events e ON e.id=m.event_id
 JOIN channel_send_state st ON st.source_id=i.source_id AND st.peer_id=i.peer_id
 WHERE i.source_id=$1 AND i.window_id=$2 AND i.disposition='stored' AND NOT m.revoked
 AND (st.last_consumed_seq IS NULL OR (length(m.seq),m.seq)>(length(st.last_consumed_seq),st.last_consumed_seq))
 AND NOT EXISTS (SELECT FROM actions a WHERE a.source_id=i.source_id AND a.event_id=i.event_id AND a.status IN ('authorized','sending','unknown','confirmed'))
 ORDER BY e.seq DESC LIMIT 1`, w.SourceID, w.WindowID).Scan(&r.EventID, &r.ThreadID, &c.WireEventID, &c.Seq, &c.PlatformMessageID,
			&c.SenderName, &c.MsgType, &c.Text, &c.Attachments, &c.PlatformAt, &c.Ordinal)
		if err == nil {
			return enqueueGatewayTurn(ctx, tx, r.EventID)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if errors.Is(err, errChannelOrder) {
		return ChannelInboxResult{OutOfOrder: true, ReceivedThrough: r.ReceivedThrough}, nil
	}
	if err != nil {
		return ChannelInboxResult{}, err
	}
	return r, nil
}

type ChannelHistoryMessage struct {
	Role, Text, SenderName, EventID string
	Attachments                     json.RawMessage
	At                              time.Time
}

// ChannelMessageText renders shared attachments the same way on the current
// turn and in L0. A non-video share's opaque ID is never a video selector.
func ChannelMessageText(text string, raw json.RawMessage) string {
	var attachments []struct{ Kind, Title, Author string }
	if len(raw) == 0 || json.Unmarshal(raw, &attachments) != nil || len(attachments) == 0 {
		return text
	}
	line := func(s string, limit int) string {
		r := []rune(strings.Join(strings.Fields(s), " "))
		return string(r[:min(len(r), limit)])
	}
	for _, a := range attachments[:min(len(attachments), 3)] {
		title := line(a.Title, 120)
		if author := line(a.Author, 40); author != "" {
			title = strings.TrimSpace(title + " · " + author)
		}
		if title == "" {
			continue
		}
		label := "分享"
		if a.Kind == "video" {
			label = "视频"
		}
		text = strings.TrimSpace(text + " [" + label + "：" + title + "]")
	}
	if text == "" {
		return "[分享了附件]"
	}
	return text
}

const channelHistorySQL = `SELECT * FROM (
 SELECT 'user' AS role,m.text_body,m.sender_name,m.event_id::text,m.attachments,m.created_at AS at
 FROM channel_messages m JOIN events e ON e.id=m.event_id AND e.source_id=m.source_id
 WHERE m.source_id=$1 AND e.thread_id=$2 AND NOT m.revoked
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.event_id)
 UNION ALL
 SELECT 'assistant',coalesce(o.payload->>'text',o.payload->'data'->>'text',''),'',coalesce(a.event_id::text,''),'[]'::jsonb,o.created_at
 FROM actions a JOIN outbox o ON o.action_id=a.id
 WHERE a.source_id=$1 AND a.thread_id=$2 AND a.status='confirmed' AND o.status='confirmed'
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=a.event_id)
 ORDER BY at DESC LIMIT $3
) h ORDER BY at`

func (s *Store) ListChannelL0History(ctx context.Context, source, thread string, limit int) ([]ChannelHistoryMessage, error) {
	rows, err := s.Pool.Query(ctx, channelHistorySQL, source, thread, limit)
	if err != nil {
		return nil, err
	}
	history, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ChannelHistoryMessage])
	for i := range history {
		if history[i].Role == "user" {
			history[i].Text = ChannelMessageText(history[i].Text, history[i].Attachments)
		}
	}
	return history, err
}

type GatewayAction struct {
	ActionID, SourceID, ThreadID, EventID, PeerID, Operation, IdempotencyKey string
	Payload                                                                  json.RawMessage
	ExpiresAt                                                                time.Time
	Fence                                                                    int64
	RetryCount                                                               int
}

// Derive the destination from the original message, never from a caller's routing hint.
func (s *Store) EnqueueGatewayOutboundAction(ctx context.Context, a GatewayAction) (string, error) {
	if a.IdempotencyKey == "" || a.ExpiresAt.IsZero() {
		return "", InputError("missing gateway action key or deadline")
	}
	payload, err := canonicalJSON(a.Payload)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(payload)
	var id string
	err = s.Pool.QueryRow(ctx, `WITH added AS (
 INSERT INTO actions(source_id,thread_id,event_id,actor_account,operation,destination,payload_hash,idempotency_key,policy_revision,status)
 SELECT s.id,e.thread_id,e.id,s.account_id,$4,m.peer_id,$5,'gateway:'||s.id::text||':'||$6,0,'authorized'
 FROM sources s JOIN events e ON e.source_id=s.id JOIN channel_messages m ON m.event_id=e.id AND m.source_id=s.id
 WHERE s.enabled AND s.kind<>'qq_onebot11' AND s.id=$1 AND e.thread_id=$2 AND e.id=$3 AND NOT m.revoked
 ON CONFLICT(idempotency_key) DO UPDATE SET idempotency_key=excluded.idempotency_key
 WHERE actions.event_id=excluded.event_id AND actions.payload_hash=excluded.payload_hash RETURNING id),
 queued AS (INSERT INTO outbox(action_id,payload_ref,payload,expires_at,status)
 SELECT id,'gateway:'||id::text,$7,$8,'pending' FROM added ON CONFLICT DO NOTHING)
 SELECT id::text FROM added`, a.SourceID, a.ThreadID, a.EventID, a.Operation, hex.EncodeToString(hash[:]), a.IdempotencyKey, a.Payload, a.ExpiresAt).Scan(&id)
	return id, err
}

const gatewayClaimSQL = `WITH candidate AS (
 SELECT o.action_id FROM outbox o
 JOIN actions a ON a.id = o.action_id
 JOIN sources s ON s.id = a.source_id
 JOIN threads t ON t.id = a.thread_id
 WHERE s.enabled AND a.source_id = $1 AND s.kind <> 'qq_onebot11'
 AND o.status = 'pending' AND a.status = 'authorized'
 AND EXISTS (SELECT FROM channel_send_state st JOIN channel_messages m ON m.event_id=a.event_id AND m.source_id=a.source_id
 WHERE st.source_id=a.source_id AND st.peer_id=a.destination AND NOT m.revoked AND NOT st.privacy_denied AND st.unresolved_action_id IS NULL
 AND (st.not_before IS NULL OR st.not_before<=now())
 AND (st.last_block_seq IS NULL OR (length(m.seq),m.seq)>(length(st.last_block_seq),st.last_block_seq))
 AND (st.last_consumed_seq IS NULL OR (length(m.seq),m.seq)>(length(st.last_consumed_seq),st.last_consumed_seq)
      OR (a.operation='send_dm_video' AND m.seq=st.last_consumed_seq AND o.payload @> '{"allow_replied":true}'::jsonb)))
 AND o.next_attempt_at <= now() AND o.expires_at > now()
 ORDER BY o.next_attempt_at, o.action_id
 LIMIT 1 FOR UPDATE OF o SKIP LOCKED
), claimed AS (
 UPDATE outbox o SET status='sending',fence=fence+1,lease_owner='gateway',lease_until=now()+interval '45 seconds'
 FROM candidate c WHERE o.action_id=c.action_id RETURNING o.*)
 UPDATE actions a SET status='sending' FROM claimed o WHERE a.id=o.action_id
 RETURNING a.id::text,a.source_id::text,a.thread_id::text,a.event_id::text,a.destination,a.operation,a.idempotency_key,o.payload,o.expires_at,o.fence,o.retry_count`

func (s *Store) ClaimGatewayOutbox(ctx context.Context, source string) (*GatewayAction, error) {
	rows, err := s.Pool.Query(ctx, gatewayClaimSQL, source)
	if err != nil {
		return nil, err
	}
	a, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[GatewayAction])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// Sweep even offline sources. Only unsent gateway rows can be cancelled here.
func (s *Store) SweepGatewayActions(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `WITH stale AS (
 SELECT o.action_id, CASE WHEN m.revoked THEN 'REVOKED' ELSE 'EXPIRED' END code
 FROM outbox o JOIN actions a ON a.id=o.action_id
 JOIN gateway_platforms p ON p.source_id=a.source_id
 JOIN channel_messages m ON m.event_id=a.event_id AND m.source_id=a.source_id
 WHERE o.status='pending' AND a.status='authorized' AND (o.expires_at<=now() OR m.revoked)
 ORDER BY o.expires_at,o.action_id LIMIT 100 FOR UPDATE OF o SKIP LOCKED
), cancelled AS (
 UPDATE outbox o SET status='cancelled',outcome_code=stale.code,lease_owner=NULL,lease_until=NULL
 FROM stale WHERE o.action_id=stale.action_id RETURNING o.action_id)
 UPDATE actions a SET status='not_sent' FROM cancelled WHERE a.id=cancelled.action_id`)
	return err
}

// A retry is only for an explicit not_sent response. Keep the action and
// idempotency key and fence off stale settlements when it is claimed again.
func (s *Store) RetryGatewayAction(ctx context.Context, a GatewayAction, code string, afterMS int64) error {
	_, err := s.Pool.Exec(ctx, `WITH deferred AS (
 UPDATE outbox o SET status='pending',retry_count=retry_count+1,outcome_code=$4,
 lease_owner=NULL,lease_until=NULL,next_attempt_at=now()+$5::bigint*interval '1 millisecond'
 FROM actions a JOIN gateway_platforms p ON p.source_id=a.source_id
 WHERE a.id=$1 AND a.source_id=$2 AND o.action_id=a.id AND o.fence=$3 AND o.status='sending' AND a.status='sending'
 RETURNING o.action_id,o.next_attempt_at
), authorized AS (
 UPDATE actions a SET status='authorized' FROM deferred d WHERE a.id=d.action_id
 RETURNING a.source_id,a.destination,d.next_attempt_at)
 UPDATE channel_send_state st SET not_before=greatest(st.not_before,a.next_attempt_at),updated_at=now()
 FROM authorized a WHERE st.source_id=a.source_id AND st.peer_id=a.destination`, a.ActionID, a.SourceID, a.Fence, code, afterMS)
	return err
}

func (s *Store) SettleGatewayOutboxConfirmed(ctx context.Context, a GatewayAction, messageID, receipt string) error {
	return s.settleGateway(ctx, a, "confirmed", "confirmed", "", messageID, receipt)
}
func (s *Store) SettleGatewayOutboxCancelled(ctx context.Context, a GatewayAction, code string) error {
	return s.settleGateway(ctx, a, "cancelled", "not_sent", code, "", "")
}
func (s *Store) SettleGatewayOutboxFailed(ctx context.Context, a GatewayAction, code string) error {
	return s.settleGateway(ctx, a, "not_sent", "not_sent", code, "", "")
}
func (s *Store) SettleGatewayOutboxUnknown(ctx context.Context, a GatewayAction, code string) error {
	return s.settleGateway(ctx, a, "unknown", "unknown", code, "", "")
}

func (s *Store) settleGateway(ctx context.Context, a GatewayAction, outcome, status, code, messageID, receipt string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var peer, seq string
		err := tx.QueryRow(ctx, `WITH settled AS (
 UPDATE outbox o SET status=$4,outcome_code=nullif($5,''),platform_message_id=nullif($6,''),lease_owner=NULL,lease_until=NULL
 FROM actions a JOIN sources s ON s.id=a.source_id
 WHERE o.action_id=a.id AND a.id=$1 AND a.source_id=$2 AND o.fence=$3 AND s.kind<>'qq_onebot11'
 AND o.status IN ('sending','unknown') AND a.status=o.status RETURNING o.action_id)
 UPDATE actions a SET status=$7,platform_receipt=nullif($8,'') FROM settled,channel_messages m
 WHERE a.id=settled.action_id AND m.event_id=a.event_id AND m.source_id=a.source_id RETURNING a.destination,m.seq`,
			a.ActionID, a.SourceID, a.Fence, outcome, code, messageID, status, receipt).Scan(&peer, &seq)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE channel_send_state SET
 last_block_seq=CASE WHEN $6='NON_MUTUAL_LIMIT' THEN $5 ELSE last_block_seq END,
 privacy_denied=privacy_denied OR $6='PEER_DENIED',
 unresolved_action_id=CASE WHEN $3='unknown' THEN $4::uuid WHEN unresolved_action_id=$4 THEN NULL ELSE unresolved_action_id END,
 last_consumed_seq=CASE WHEN $3='confirmed' AND (last_consumed_seq IS NULL OR (length(last_consumed_seq),last_consumed_seq)<(length($5::text),$5))
 THEN $5 ELSE last_consumed_seq END,updated_at=now() WHERE source_id=$1 AND peer_id=$2`, a.SourceID, peer, status, a.ActionID, seq, code)
		return err
	})
}

// A lost send lease requires get_delivery, never a second POST.
func (s *Store) ListUnresolvedGatewayActions(ctx context.Context, source string) ([]GatewayAction, error) {
	_, err := s.Pool.Exec(ctx, `WITH expired AS (
 UPDATE outbox o SET status='unknown',lease_owner=NULL,lease_until=NULL,outcome_code='expired_send_lease'
 FROM actions a JOIN gateway_platforms p ON p.source_id=a.source_id
 WHERE a.id=o.action_id AND a.source_id=$1 AND o.status='sending' AND o.lease_until<=now() RETURNING o.action_id),
 changed AS (UPDATE actions SET status='unknown' FROM expired WHERE id=expired.action_id RETURNING id,destination)
 UPDATE channel_send_state st SET unresolved_action_id=changed.id,updated_at=now() FROM changed
 WHERE st.source_id=$1 AND st.peer_id=changed.destination`, source)
	if err != nil {
		return nil, err
	}
	// Four five-second checks fit inside the sender's 25s budget. Reserve
	// them before IO so repeated timeouts cannot monopolize the front.
	rows, err := s.Pool.Query(ctx, `WITH due AS (
 SELECT o.action_id FROM outbox o JOIN actions a ON a.id=o.action_id
 JOIN gateway_platforms p ON p.source_id=a.source_id
 WHERE a.source_id=$1 AND o.status='unknown' AND a.status='unknown' AND o.next_attempt_at<=now()
 ORDER BY o.next_attempt_at,o.action_id LIMIT 4 FOR UPDATE OF o SKIP LOCKED)
 UPDATE outbox o SET next_attempt_at=now()+interval '25 seconds' FROM due,actions a
 WHERE o.action_id=due.action_id AND a.id=o.action_id
 RETURNING a.id::text,a.source_id::text,a.thread_id::text,a.event_id::text,a.destination,a.operation,a.idempotency_key,o.payload,o.expires_at,o.fence,o.retry_count`, source)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[GatewayAction])
}

const botPublicMemorySQL = `SELECT left(body,500) || coalesce((SELECT ' '||f.title||' '||f.url FROM bot_life_feeds f WHERE f.promoted_memory_id=m.id AND f.source_id=m.source_id AND f.video_bvid<>'' LIMIT 1),'') FROM user_memories m
 WHERE subject='bot_self' AND visibility='BOT_PUBLIC' AND visibility_level='chat_shareable'
 AND active AND external_allowed AND thread_id IS NULL ORDER BY id DESC LIMIT $1`

func (s *Store) ListBotPublicMemories(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.Pool.Query(ctx, botPublicMemorySQL, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Store) GetChannelSendState(ctx context.Context, source, peer string) (ChannelSendState, error) {
	st := ChannelSendState{SourceID: source, PeerID: peer}
	err := s.Pool.QueryRow(ctx, `SELECT last_block_seq,last_consumed_seq,privacy_denied,not_before,unresolved_action_id::text FROM channel_send_state WHERE source_id=$1 AND peer_id=$2`, source, peer).Scan(&st.LastBlockSeq, &st.LastConsumedSeq, &st.PrivacyDenied, &st.NotBefore, &st.UnresolvedActionID)
	return st, err
}

type ChannelSendState struct {
	SourceID, PeerID                                  string
	LastBlockSeq, LastConsumedSeq, UnresolvedActionID *string
	PrivacyDenied                                     bool
	NotBefore                                         *time.Time
}

type GatewayRecentInbound struct {
	EventID     string     `json:"event_id"`
	PeerID      string     `json:"peer_id"`
	SenderName  string     `json:"sender_name"`
	MsgKey      string     `json:"msg_key"`
	Seq         string     `json:"seq"`
	MsgType     string     `json:"msg_type"`
	TextPreview string     `json:"text_preview"`
	PlatformAt  *time.Time `json:"platform_at"`
	Revoked     bool       `json:"revoked"`
	CreatedAt   time.Time  `json:"created_at"`
}

type GatewayRecentOutbound struct {
	ActionID          string    `json:"action_id"`
	IdempotencyKey    string    `json:"idempotency_key"`
	PeerID            string    `json:"peer_id"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	OutcomeCode       string    `json:"outcome_code"`
	PlatformMessageID string    `json:"platform_message_id"`
	CreatedAt         time.Time `json:"created_at"`
}

type GatewayRecentActivity struct {
	Inbound  []GatewayRecentInbound  `json:"inbound"`
	Outbound []GatewayRecentOutbound `json:"outbound"`
}

const recentInboundSQL = `SELECT event_id::text, peer_id, sender_name, platform_message_id, seq, msg_type,
 left(text_body,120), platform_at, revoked, created_at FROM channel_messages
 WHERE source_id=$1 ORDER BY created_at DESC LIMIT $2`
const recentOutboundSQL = `SELECT a.id::text, a.idempotency_key, a.destination, a.operation, a.status,
 coalesce(o.outcome_code,''), coalesce(o.platform_message_id,''), a.created_at
 FROM actions a LEFT JOIN outbox o ON o.action_id=a.id
 WHERE a.source_id=$1 ORDER BY a.created_at DESC LIMIT $2`

func (s *Store) ListGatewayRecentActivity(ctx context.Context, sourceID string, limit int) (GatewayRecentActivity, error) {
	out := GatewayRecentActivity{Inbound: []GatewayRecentInbound{}, Outbound: []GatewayRecentOutbound{}}
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 20)
	rows, err := s.Pool.Query(ctx, recentInboundSQL, sourceID, limit)
	if err != nil {
		return out, err
	}
	out.Inbound, err = pgx.AppendRows(out.Inbound, rows, pgx.RowToStructByPos[GatewayRecentInbound])
	if err != nil {
		return out, err
	}
	rows, err = s.Pool.Query(ctx, recentOutboundSQL, sourceID, limit)
	if err != nil {
		return out, err
	}
	out.Outbound, err = pgx.AppendRows(out.Outbound, rows, pgx.RowToStructByPos[GatewayRecentOutbound])
	return out, err
}
