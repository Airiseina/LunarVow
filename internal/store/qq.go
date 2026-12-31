package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/calendar"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/storage"
	"lunarvow/internal/worker/sticker"
)

type QQStore struct {
	JudgeGroup        func(context.Context, string, []string) (model.GroupDecision, error)
	GroupImage        func(context.Context, qq.Segment) (string, error)
	Pool              *pgxpool.Pool
	SourceID, Account string
	AdminID           string
	WeatherCity       string
	Weather           *calendar.Weather
	Memory            MemoryServices
	Blobs             storage.BlobStore
	RSI               *RSI
	StickerPatrol     sticker.PatrolFunc
	// Wired before ingress starts; the callback sends a nonblocking scheduler signal.
	OnChatToolWake func()
	OnGroupWake    func()
	groupWakes     *groupWakeHistory
}

func OpenQQ(ctx context.Context, pool *pgxpool.Pool, account string) (*QQStore, error) {
	s := &QQStore{Pool: pool, Account: account, groupWakes: &groupWakeHistory{}}
	err := pool.QueryRow(ctx, `INSERT INTO sources(kind,account_id) VALUES('qq_onebot11',$1)
 ON CONFLICT(kind,account_id) DO UPDATE SET account_id=EXCLUDED.account_id RETURNING id::text`, account).Scan(&s.SourceID)
	return s, err
}
func (s *QQStore) Filter(ctx context.Context, reason string) error {
	slog.InfoContext(ctx, "入站消息已过滤", "source", s.SourceID, "reason", reason)
	_, err := s.Pool.Exec(ctx, `INSERT INTO qq_filter_counts(source_id,reason) VALUES($1,$2)
 ON CONFLICT(source_id,day,reason) DO UPDATE SET count=qq_filter_counts.count+1`, s.SourceID, reason)
	return err
}

// Accept commits the event, thread sequence and proposed fixed reply together.
// The thread row serializes concurrent deliveries; duplicates never consume seq.
func (s *QQStore) Accept(ctx context.Context, m qq.Message, p qq.Policy, chat ...bool) (bool, error) {
	if len(chat) > 0 && chat[0] {
		return s.AcceptChat(ctx, m, p, ChatIngress{})
	}
	return s.accept(ctx, m, p, nil)
}
func (s *QQStore) AcceptChat(ctx context.Context, m qq.Message, p qq.Policy, in ChatIngress) (bool, error) {
	return s.accept(ctx, m, p, &in)
}
func (s *QQStore) accept(ctx context.Context, m qq.Message, p qq.Policy, in *ChatIngress, rosters ...qq.GroupRoster) (bool, error) {
	// Snapshot flags can only be supplied by trusted ingress, never Normalize.
	if in != nil && m.Kind == "group" && !m.Anonymous && m.Observed && m.ReplyID != "" && (p.TrialGroup == "" || m.Group == p.TrialGroup) {
		isBot := false
		for _, seg := range m.Segments {
			isBot = isBot || seg.Type == "reply" && seg.Data["quoted_bot"] == "1"
		}
		if !isBot {
			_, bot, err := s.ResolveReplyTarget(ctx, m.ThreadKey, m.ReplyID)
			if err != nil {
				return false, err
			}
			isBot = bot
		}
		if isBot {
			m.Mentioned, m.Observed = true, false
		}
	}
	span := oteltrace.SpanFromContext(ctx)
	outcome := "ignored"
	defer func() { span.SetAttributes(attribute.String("outcome", outcome)) }()
	var wake *groupWakeStamp
	var wakeThread string
	var notifyGroup bool
	// The thread row serializes ingress. Publish wake stamps and notifications
	// only after the short evaluation window has committed.
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var enabled bool
	if err = tx.QueryRow(ctx, `SELECT enabled FROM sources WHERE id=$1 FOR SHARE`, s.SourceID).Scan(&enabled); err != nil {
		return false, err
	}
	if !enabled {
		return false, nil
	}
	key, err := tx.Exec(ctx, `INSERT INTO qq_ingress_keys(source_id,dedup_key) VALUES($1,$2) ON CONFLICT DO NOTHING`, s.SourceID, m.DedupKey)
	if err != nil {
		return false, err
	}
	if key.RowsAffected() == 0 {
		outcome = "duplicate"
		return false, tx.Commit(ctx)
	}
	drop := func(reason string) (bool, error) {
		outcome = "filtered"
		span.SetAttributes(attribute.String("filter_reason", reason))
		slog.InfoContext(ctx, "入站准入未通过", "reason", reason, "actor", m.Actor, "kind", m.Kind, "group", m.Group)
		_, err := tx.Exec(ctx, `INSERT INTO qq_filter_counts(source_id,reason) VALUES($1,$2)
		    ON CONFLICT(source_id,day,reason) DO UPDATE SET count=qq_filter_counts.count+1`, s.SourceID, reason)
		if err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}
	allowed, err := s.replyAllowed(ctx, tx, m.Kind, m.Actor, m.Group, redline.Clear)
	if err != nil {
		return false, err
	}
	if !allowed {
		return drop("negative_affinity")
	}
	if m.Observed {
		if p.TrialGroup != "" && m.Group != p.TrialGroup {
			return drop("not_trial_group")
		}
		if m.Anonymous {
			return drop("anonymous_group")
		}
		if !p.CanSend(m.Kind, m.Group) {
			return drop("disabled_group")
		}
	}
	var thread string
	err = tx.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id,group_id) VALUES($1,$2,NULLIF($3,''),NULLIF($4,''))
 ON CONFLICT(logical_key) DO UPDATE SET logical_key=EXCLUDED.logical_key RETURNING id::text`, m.ThreadKey, m.Kind, owner(m), m.Group).Scan(&thread)
	if err != nil {
		return false, err
	}
	span.SetAttributes(attribute.String("thread_id", thread))
	var roster qq.GroupRoster
	if len(rosters) > 0 {
		roster = rosters[0]
	}
	if in != nil {
		roster = in.Roster
	}
	friend := m.Kind == "dm" || m.Kind == "group" && roster.SenderIsFriend && !m.Anonymous
	if m.Kind == "group" {
		if err = s.seedGroup(ctx, tx, thread, m, roster); err != nil {
			return false, err
		}
		if err = tx.QueryRow(ctx, `SELECT score>=0 FROM qq_group_activity WHERE thread_id=$1 FOR UPDATE`, thread).Scan(&allowed); err != nil {
			return false, err
		}
		if !allowed {
			return drop("negative_affinity")
		}
	}
	level := p.CheckText(m.Text)
	if !m.Anonymous && (friend || level != redline.Clear) {
		if _, err = tx.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, s.SourceID, m.Actor); err != nil {
			return false, err
		}
	}
	if !m.Anonymous {
		if err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT score>=0 FROM qq_relations
		    WHERE source_id=$1 AND actor_id=$2 FOR UPDATE),true)`, s.SourceID, m.Actor).Scan(&allowed); err != nil {
			return false, err
		}
		if !allowed {
			return drop("negative_affinity")
		}
	}
	if level != redline.Clear && p.CanSend(m.Kind, m.Group) {
		blocked, err := s.applyAffinity(ctx, tx, m, thread, friend, level)
		if err != nil {
			return false, err
		}
		if blocked {
			return drop("redline")
		}
	}
	if isPokeMessage(m) {
		var cooling bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM events e JOIN qq_messages q ON q.event_id=e.id
		 WHERE e.thread_id=$1 AND e.actor_id=$2 AND q.segments @> '[{"type":"poke"}]'
		 AND (e.received_at>now()-interval '10 seconds' OR e.chat_pending OR EXISTS(
		 SELECT FROM turns tr JOIN events first ON first.id=tr.input_event_id
		 WHERE tr.thread_id=e.thread_id AND tr.input_actor=e.actor_id AND e.seq BETWEEN first.seq AND tr.input_watermark
		 AND tr.status IN ('queued','running'))))`, thread, m.Actor).Scan(&cooling); err != nil {
			return false, err
		}
		if cooling {
			return drop("poke_cooldown")
		}
	}
	matched, matchErr := s.enqueueChatTool(ctx, tx, m, p, thread, friend)
	if matchErr != nil {
		return false, matchErr
	}
	if matched {
		if err = tx.Commit(ctx); err != nil {
			return false, err
		}
		if s.OnChatToolWake != nil {
			s.OnChatToolWake()
		}
		outcome = "chat_tool"
		return true, nil
	}
	if m.Observed && in == nil {
		return drop("chat_disabled")
	}
	if err = s.privateActivity(ctx, tx, m.Kind, m.Actor, thread, friend); err != nil {
		return false, err
	}
	if m.Observed {
		var eligible bool
		if err = tx.QueryRow(ctx, `SELECT `+familiarGroup+` FROM qq_group_activity g WHERE g.thread_id=$1`, thread).Scan(&eligible); err != nil {
			return false, err
		}
		// Retain reusable media so an administrator can quote it in the same group.
		media := make([]qq.Segment, 0)
		for _, seg := range m.Segments {
			if key, ref := sticker.Reference(seg); key != "" {
				media = append(media, ref)
			}
		}
		if !eligible && len(media) > 0 {
			m.Segments = media
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_scopes WHERE thread_id=$1 AND collect)`, thread).Scan(&eligible); err != nil {
				return false, err
			}
			m.Text = ""
		}
		if !eligible {
			var muted bool
			if err = tx.QueryRow(ctx, `SELECT coalesce(muted_until>now(),false) FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&muted); err != nil {
				return false, err
			}
			if muted {
				return drop("group_muted")
			}
			return drop("low_group_score")
		}
		hasMedia := len(media) > 0
		for _, seg := range m.Segments {
			hasMedia = hasMedia || seg.Type == "image" || seg.Type == "mface" || seg.Type == "bilibili_video" || seg.Type == "forward" && seg.Data["id"] != ""
		}
		if strings.TrimSpace(m.Text) == "" && !hasMedia {
			return drop("empty_group_message")
		}

	}
	var seq int64
	if err = tx.QueryRow(ctx, `UPDATE threads SET next_seq=next_seq+1 WHERE id=$1 RETURNING next_seq-1`, thread).Scan(&seq); err != nil {
		return false, err
	}
	var event string
	err = tx.QueryRow(ctx, `INSERT INTO events(source_id,dedup_key,thread_id,seq,kind,actor_id,occurred_at,qq_observed) VALUES($1,$2,$3,$4,'qq_message',$5,$6,$7) RETURNING id::text`, s.SourceID, m.DedupKey, thread, seq, m.Actor, m.OccurredAt, m.Observed).Scan(&event)
	if err != nil {
		return false, err
	}
	span.SetAttributes(attribute.String("event_id", event))
	segments, err := json.Marshal(m.Segments)
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO qq_messages(event_id,platform_message_id,text_body,segments,reply_to_message_id,anonymous,sender_is_friend,memory_eligible,sender_name)
	    VALUES($1,$2,$3,$4,NULLIF($5,''),$6,$7,$7 AND EXISTS(
	      SELECT 1 FROM qq_relations WHERE source_id=$8 AND actor_id=$9 AND score>=60),$10)`,
		event, m.MessageID, m.Text, segments, m.ReplyID, m.Anonymous, friend, s.SourceID, m.Actor, qq.CleanName(m.DisplayName)); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE events SET content_ref=$2 WHERE id=$1`, event, "qq_message:"+event); err != nil {
		return false, err
	}
	// This records field names only. It neither downloads nor collects media.
	for _, segment := range m.Segments {
		switch segment.Type {
		case "image", "face", "mface":
		default:
			continue
		}
		keys := make([]string, 0, len(segment.Data))
		for k := range segment.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fields, _ := json.Marshal(keys)
		_, err = tx.Exec(ctx, `INSERT INTO qq_media_observations(source_id,segment_type,field_names) VALUES($1,$2,$3)
  ON CONFLICT(source_id,segment_type) DO UPDATE SET field_names=EXCLUDED.field_names,count=qq_media_observations.count+1,last_seen_at=now()`, s.SourceID, segment.Type, fields)
		if err != nil {
			return false, err
		}
	}
	if p.CanSend(m.Kind, m.Group) {
		if in != nil {
			if err = s.collectStickers(ctx, tx, m, event, thread); err != nil {
				return false, err
			}
		}
		if m.Observed && strings.TrimSpace(m.Text) == "" {
			hasImage := false
			for _, segment := range m.Segments {
				hasImage = hasImage || segment.Type == "image" || segment.Type == "mface" || segment.Type == "bilibili_video" || segment.Type == "forward" && segment.Data["id"] != ""
			}
			if !hasImage {
				return true, tx.Commit(ctx)
			}
		}
		if m.Observed {
			err = s.assignTopic(ctx, tx, m, event, thread)
			if err == nil {
				var eligible bool
				err = tx.QueryRow(ctx, `SELECT `+familiarGroup+` FROM qq_group_activity g WHERE thread_id=$1`, thread).Scan(&eligible)
				if err == nil && eligible {
					err = s.queueGroupMessage(ctx, tx, thread, event, seq)
					if err == nil {
						outcome = "queued"
					}
				}
				if err == nil && eligible {
					var quoted bool
					err = tx.QueryRow(ctx, `SELECT coalesce((SELECT quoted_action_id IS NOT NULL FROM qq_topic_members WHERE event_id=$1),false)`, event).Scan(&quoted)
					if err == nil && quoted {
						// An explicit reply to the bot is independent of implicit
						// continuation age, topic coverage and one-anchor limits.
						err = s.activateGroup(ctx, tx, thread)
						notifyGroup = err == nil
					} else if err == nil {
						botName := ""
						if in != nil {
							botName = in.BotName
						}
						wake, err = s.wakeCoolingGroup(ctx, tx, thread, event, m, botName)
						wakeThread = thread
						notifyGroup = err == nil && wake != nil
					}
				}
			}
		} else if in != nil {
			if m.Kind == "group" && m.Mentioned {
				if _, err = tx.Exec(ctx, `UPDATE qq_group_activity SET ignored_streak=0,last_proactive_reply_at=NULL WHERE thread_id=$1`, thread); err != nil {
					return false, err
				}
				if _, err = tx.Exec(ctx, `UPDATE events SET chat_pending=false WHERE thread_id=$1
				    AND chat_pending AND qq_observed AND seq<$2`, thread, seq); err != nil {
					return false, err
				}
			}
			err = s.dispatch(ctx, tx, m, event, thread, *in)
			if err == nil {
				outcome = "direct"
			}
			if err == nil && m.Kind == "group" && m.Mentioned {
				err = s.activateGroup(ctx, tx, thread)
			}
		} else {
			err = s.enqueue(ctx, tx, m, event, thread, "", qq.FixedReply, nil)
			if err == nil {
				outcome = "direct"
			}
		}
		if err != nil {
			return false, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	if wake != nil {
		s.rememberGroupWake(wakeThread, *wake)
	}
	if notifyGroup && s.OnGroupWake != nil {
		s.OnGroupWake()
	}
	slog.InfoContext(ctx, "QQ 消息已入库", "event", event, "thread", thread, "actor", m.Actor, "kind", m.Kind, "observed", m.Observed, "seq", seq)
	return true, nil
}

func (s *QQStore) enqueue(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, turn, text string, deadline *time.Time, replies ...taskReply) error {
	operation, params := qq.TextReply(m, text)
	// Persist the selection alongside the fallback so history and policy checks
	// keep seeing plain text. The sender consumes this field before OneBot IO.
	if len(replies) > 0 && replies[0].Video != nil {
		if ark := replies[0].Video.ArkParams(); ark != nil {
			params["qq_video"] = ark
		}
	}
	var creator string
	if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT b.creator_actor_id FROM bot_schedules b WHERE b.fired_event_id=$1 AND b.kind='reminder' AND b.target_kind='group'),'')`, event).Scan(&creator); err != nil {
		return err
	}
	if creator != "" {
		params["message"] = []qq.Segment{{Type: "at", Data: map[string]string{"qq": creator}}, {Type: "text", Data: map[string]string{"text": " " + text}}}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	payload, err := canonicalJSON(raw)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(payload)
	key := "qq:event:" + event
	if turn != "" {
		key = "qq:turn:" + turn
	}
	var meta taskReply
	if len(replies) > 0 {
		meta = replies[0]
		if meta.Proactive == "dm" {
			key = "qq:dm-open:" + event
		} else if meta.Kind == "" {
			// A conversation reply may carry only the memory revision.
		} else if meta.Kind == "command" {
			key = fmt.Sprintf("task:command:%s:%d", event, meta.Part)
		} else {
			key = fmt.Sprintf("task:%d:%d:%s:%d", meta.Ticket, meta.Revision, meta.Kind, meta.Part)
		}
	}
	var action string
	err = tx.QueryRow(ctx, `INSERT INTO actions(source_id,event_id,thread_id,actor_account,operation,destination,payload_hash,idempotency_key,policy_revision,status,turn_id,ticket_id,input_revision,task_reply_kind,task_part,qq_proactive,qq_media_id,qq_media_revision,qq_poke_target)
	  VALUES($1,$2,$3,$4,$5,$6,$7,$8,0,'authorized',NULLIF($9,'')::uuid,NULLIF($10::bigint,0),NULLIF($11::bigint,0),NULLIF($12,''),$13,$14,NULLIF($15::bigint,0),NULLIF($16::bigint,0),$17) RETURNING id::text`,
		s.SourceID, event, thread, s.Account, operation, m.ThreadKey, hex.EncodeToString(hash[:]), key, turn, meta.Ticket, meta.Revision, meta.Kind, meta.Part, meta.Proactive, meta.MediaID, meta.MediaVersion, meta.PokeTarget).Scan(&action)
	if err != nil {
		return err
	}
	lifetime := 600
	if m.Kind == "group" {
		lifetime = 180
	}
	_, err = tx.Exec(ctx, `INSERT INTO outbox(action_id,payload_ref,payload,expires_at,status,memory_epoch)
	  VALUES($1,$2,$3,LEAST(now()+$4*interval '1 second',$5::timestamptz),'pending',NULLIF($6::bigint,0))`, action, "inline:qq:"+action, payload, lifetime, deadline, meta.MemoryEpoch)
	return err
}
func owner(m qq.Message) string {
	if m.Kind == "group" || m.Anonymous {
		return ""
	}
	return m.Actor
}

func canonicalJSON(raw []byte) ([]byte, error) {
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

type QQDelivery struct {
	VideoBindingID                             string
	TurnID                                     string
	ActionID, ThreadID, Kind, Group, Operation string
	Owner, Text                                string
	Payload                                    []byte
	Fence                                      int64
	ExpiresAt                                  *time.Time
	TaskID, TaskRevision                       int64
	TaskKind                                   string
	MemoryEpoch                                int64
	EventID, Proactive                         string
	ScheduleKind                               string
	MediaID, MediaVersion                      int64
	PokeTarget                                 string
}

func (s *QQStore) Claim(ctx context.Context, worker string, p qq.Policy) (*QQDelivery, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	d := &QQDelivery{}
	var hash string
	var expired bool
	err = tx.QueryRow(ctx, `SELECT o.action_id::text,a.thread_id::text,t.kind,COALESCE(t.group_id,''),COALESCE(t.owner_id,(SELECT actor_id FROM events WHERE id=a.event_id),''),a.operation,o.payload,o.fence,a.payload_hash,o.expires_at,COALESCE(o.expires_at<=clock_timestamp(),true),
	    COALESCE(a.ticket_id,0),COALESCE(a.input_revision,0),COALESCE(a.task_reply_kind,CASE WHEN a.turn_id IS NULL THEN 'command' ELSE '' END),COALESCE(o.memory_epoch,0),COALESCE(a.event_id::text,''),a.qq_proactive,
	    COALESCE(a.turn_id::text,''),COALESCE(a.qq_media_id,0),COALESCE(a.qq_media_revision,0),a.qq_poke_target,
	    COALESCE((SELECT string_agg(seg->'data'->>'text','' ORDER BY idx)
	      FROM jsonb_array_elements(CASE WHEN jsonb_typeof(o.payload->'message')='array' THEN o.payload->'message' ELSE '[]'::jsonb END)
	      WITH ORDINALITY AS part(seg,idx) WHERE seg->>'type'='text'),''),coalesce((SELECT kind FROM bot_schedules WHERE fired_event_id=a.event_id),''),
 coalesce((SELECT split_part(e.dedup_key,':',2) FROM events e WHERE e.id=a.event_id AND e.kind='qq_video_forward'),'')
 FROM outbox o JOIN actions a ON a.id=o.action_id JOIN threads t ON t.id=a.thread_id JOIN sources s ON s.id=a.source_id
 WHERE a.source_id=$1 AND o.status='pending' AND a.status='authorized' AND o.next_attempt_at<=now() AND s.enabled
	AND (a.task_reply_kind IS DISTINCT FROM 'result' OR NOT EXISTS(
	   SELECT 1 FROM actions prior JOIN outbox q ON q.action_id=prior.id
	   WHERE prior.ticket_id=a.ticket_id AND prior.input_revision=a.input_revision AND prior.task_reply_kind='result'
	     AND prior.task_part<a.task_part AND q.status IN ('pending','sending')))
	ORDER BY (a.qq_proactive<>'') ASC,o.created_at,a.task_part,o.action_id LIMIT 1 FOR UPDATE OF o SKIP LOCKED`, s.SourceID).
		Scan(&d.ActionID, &d.ThreadID, &d.Kind, &d.Group, &d.Owner, &d.Operation, &d.Payload, &d.Fence, &hash, &d.ExpiresAt, &expired, &d.TaskID, &d.TaskRevision, &d.TaskKind, &d.MemoryEpoch, &d.EventID, &d.Proactive, &d.TurnID, &d.MediaID, &d.MediaVersion, &d.PokeTarget, &d.Text, &d.ScheduleKind, &d.VideoBindingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// jsonb reorders keys, so hash the same canonical JSON representation as Accept.
	encoded, parseErr := canonicalJSON(d.Payload)
	digest := sha256.Sum256(encoded)
	code := ""
	if !p.CanSend(d.Kind, d.Group) {
		code = "policy_revoked"
	} else if expired {
		code = "delivery_expired"
	} else if parseErr != nil || hash != hex.EncodeToString(digest[:]) {
		code = "payload_changed"
	}
	if code == "" {
		allowed, err := s.replyAllowed(ctx, tx, d.Kind, d.Owner, d.Group, p.CheckText(d.Text))
		if err != nil {
			return nil, err
		}
		if !allowed {
			code = "affinity_or_redline"
		}
	}
	if code == "" && d.TaskID != 0 && d.TaskRevision != 0 {
		ok, err := taskDeliveryActive(ctx, tx, d)
		if err != nil {
			return nil, err
		}
		if !ok {
			code = "task_revision_revoked"
		}
	}
	if code == "" && d.MemoryEpoch != 0 {
		epoch, err := currentMemory(ctx, tx, AccessScope{Source: s.SourceID, Thread: d.ThreadID, Actor: d.Owner}, true)
		if err != nil {
			return nil, err
		}
		refs, err := memoryReferencesCurrent(ctx, tx, d.ActionID, true)
		if err != nil {
			return nil, err
		}
		if epoch != d.MemoryEpoch || !refs {
			code = "memory_scope_changed"
		}
	}
	if code == "" && d.Proactive != "" && d.Text != "" {
		var repeated bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM events e JOIN bot_recent_openings r ON r.source_id=e.source_id
 WHERE e.id=$1 AND e.kind IN ('qq_dm_open','qq_group_open') AND e.open_feed_id IS NULL AND r.mentioned_at>now()-interval '48 hours'
 AND r.dedup_key='topic:'||md5(lower(regexp_replace($2,'[[:space:][:punct:]]','','g')))
 AND NOT EXISTS(SELECT FROM proactive_followups p WHERE p.trigger_event_id=e.id))`, d.EventID, d.Text).Scan(&repeated)
		if err != nil {
			return nil, err
		}
		if repeated {
			code = "recent_opening"
		}
	}
	if code == "" && d.Proactive != "" {
		ok, err := s.proactiveActive(ctx, tx, d, p)
		if err != nil {
			return nil, err
		}
		if !ok {
			code = "participation_revoked"
		}
	}
	if code != "" {
		if _, err = tx.Exec(ctx, `UPDATE outbox SET status='cancelled',outcome_code=$2 WHERE action_id=$1`, d.ActionID, code); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE actions SET status='rejected' WHERE id=$1`, d.ActionID); err != nil {
			return nil, err
		}
		if err = releaseUnsentFeed(ctx, tx, d.ActionID); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	d.Fence++
	if _, err = tx.Exec(ctx, `UPDATE outbox SET status='sending',fence=$2,lease_owner=$3,lease_until=now()+interval '45 seconds' WHERE action_id=$1`, d.ActionID, d.Fence, worker); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `UPDATE actions SET status='sending' WHERE id=$1`, d.ActionID); err != nil {
		return nil, err
	}
	return d, tx.Commit(ctx)
}

type taskQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func taskDeliveryActive(ctx context.Context, q taskQuery, d *QQDelivery) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tickets WHERE id=$1 AND input_revision=$2 AND thread_id=$3
	    AND workflow='chat.lookup.v1' AND deadline_at>clock_timestamp() AND state IN ('succeeded','failed') FOR SHARE)`,
		d.TaskID, d.TaskRevision, d.ThreadID).Scan(&ok)
	return ok, err
}
func (s *QQStore) TaskDeliveryActive(ctx context.Context, d *QQDelivery) (bool, error) {
	if d.VideoBindingID != "" {
		var ok bool
		err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM platform_identity_bindings b JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id
 WHERE b.id=$1 AND b.status='approved' AND b.qq_source_id=$2 AND b.qq_actor_id=$3 AND r.score>=60)`, d.VideoBindingID, s.SourceID, d.Owner).Scan(&ok)
		return ok, err
	}
	if d.MemoryEpoch != 0 {
		epoch, err := currentMemory(ctx, s.Pool, AccessScope{Source: s.SourceID, Thread: d.ThreadID, Actor: d.Owner}, false)
		if err != nil || epoch != d.MemoryEpoch {
			return false, err
		}
	}
	if ok, err := memoryReferencesCurrent(ctx, s.Pool, d.ActionID, true); err != nil || !ok {
		return false, err
	}
	if d.TaskID == 0 || d.TaskRevision == 0 {
		return true, nil
	}
	return taskDeliveryActive(ctx, s.Pool, d)
}

// Finish is monotonic: a timeout cannot overwrite a confirmed late receipt.
// A platform receipt may resolve unknown/needs_attention, but never enqueue again.
func (s *QQStore) Finish(ctx context.Context, action string, fence int64, state, code, messageID string, bubbleIDs ...string) error {
	slog.InfoContext(ctx, "QQ 出站回执", "action", action, "state", state, "code", code)
	switch state {
	case "confirmed", "unknown", "not_sent":
	default:
		return errors.New("invalid delivery outcome")
	}
	if state == "confirmed" && !qq.ID(messageID).ValidMessage() {
		return errors.New("confirmation requires a platform message ID")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var current, thread string
	var actualFence int64
	err = tx.QueryRow(ctx, `SELECT o.status,a.thread_id::text,o.fence FROM outbox o JOIN actions a ON a.id=o.action_id
 WHERE o.action_id=$1 AND a.source_id=$2 FOR UPDATE OF o`, action, s.SourceID).Scan(&current, &thread, &actualFence)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if fence != 0 && actualFence != fence {
		return nil
	}
	if state == "confirmed" {
		if err = s.recordBubbleAnchors(ctx, tx, action, append(append([]string(nil), bubbleIDs...), messageID)); err != nil {
			return err
		}
	} else if current != "confirmed" && fence != 0 {
		// A part echo may arrive while the synchronous sender is still waiting.
		// Its anchor proves partial delivery even if that wait later times out.
		var confirmed string
		err = tx.QueryRow(ctx, `SELECT platform_message_id FROM message_anchors WHERE action_id=$1 ORDER BY created_at,platform_message_id LIMIT 1`, action).Scan(&confirmed)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if confirmed != "" {
			state, code, messageID = "confirmed", "partial_delivery", confirmed
		}
	}
	if !deliveryFinishAllowed(current, state, code, fence != 0) {
		return tx.Commit(ctx)
	}
	if current != "sending" && state == "unknown" {
		return nil
	}
	if current == "sending" && state == "not_sent" && code == "not_submitted" {
		tag, err := tx.Exec(ctx, `UPDATE outbox SET status='pending',retry_count=retry_count+1,
			next_attempt_at=now()+power(2,retry_count)*interval '1 second',outcome_code='retry_not_submitted',
			lease_owner=NULL,lease_until=NULL WHERE action_id=$1 AND retry_count<2 AND expires_at>now()`, action)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			if _, err = tx.Exec(ctx, `UPDATE actions SET status='authorized' WHERE id=$1`, action); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE outbox SET status=$2,outcome_code=$3,platform_message_id=NULLIF($4,''),lease_owner=NULL,lease_until=NULL WHERE action_id=$1`, action, state, code, messageID); err != nil {
		return err
	}
	if state == "not_sent" {
		if err = releaseUnsentFeed(ctx, tx, action); err != nil {
			return err
		}
	}
	// Match hard-delete's media -> action order. NO KEY UPDATE still permits
	// concurrent enqueues to reference this image while we account for delivery.
	if state == "confirmed" {
		if _, err = tx.Exec(ctx, `SELECT m.id FROM qq_media_items m JOIN actions a ON a.qq_media_id=m.id WHERE a.id=$1 FOR NO KEY UPDATE OF m`, action); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE actions SET status=$2,platform_receipt=NULLIF($3,'') WHERE id=$1`, action, state, messageID); err != nil {
		return err
	}
	if state == "confirmed" {
		if _, err = tx.Exec(ctx, `UPDATE qq_media_items m SET use_count=m.use_count+1,last_used_at=now() FROM actions a WHERE a.id=$1 AND a.qq_media_id=m.id AND a.qq_media_attached`, action); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `SELECT id FROM threads WHERE id=$1 FOR UPDATE`, thread); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE qq_group_activity g SET last_proactive_reply_at=now() FROM actions a WHERE a.id=$1 AND a.thread_id=g.thread_id AND a.qq_proactive='group'`, action); err != nil {
			return err
		}
		if err = s.recordFeedDelivery(ctx, tx, action); err != nil {
			return err
		}
		if err = s.recordScheduleDelivery(ctx, tx, action); err != nil {
			return err
		}
		if err = s.recordProactiveDelivery(ctx, tx, action); err != nil {
			return err
		}
		if err = s.recordInteraction(ctx, tx, action); err != nil {
			return err
		}
	}
	if current != state {
		if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES('system:qq',$1,'action',$2,$3)`, "delivery_"+state, action, code); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if state == "confirmed" && current != state {
		s.NudgeMood(ctx, 0.03, 0.02, 0.01, "")
	}
	return nil
}

func (s *QQStore) recordBubbleAnchors(ctx context.Context, tx pgx.Tx, action string, ids []string) error {
	for _, id := range ids {
		if !qq.ID(id).ValidMessage() {
			return errors.New("bubble anchor requires a platform message ID")
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO message_anchors(source_id,thread_id,platform_message_id,turn_id,reply_kind,ticket_id,action_id)
 SELECT source_id,thread_id,receipt,turn_id,
 CASE WHEN ticket_id IS NOT NULL THEN 'task_'||task_reply_kind WHEN turn_id IS NULL THEN 'a2_fixed' ELSE 'chat_turn' END,ticket_id,id
 FROM actions CROSS JOIN unnest($3::text[]) receipt WHERE id=$1 AND source_id=$2 ON CONFLICT DO NOTHING`, action, s.SourceID, ids)
	return err
}

// RecordBubbleReceipt records part echoes without finishing an in-flight burst.
// Once the sender has finished, a late successful part can resolve uncertainty.
func (s *QQStore) RecordBubbleReceipt(ctx context.Context, action, messageID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var state string
	var fence int64
	err = tx.QueryRow(ctx, `SELECT o.status,o.fence FROM outbox o JOIN actions a ON a.id=o.action_id
 WHERE a.id=$1 AND a.source_id=$2 FOR UPDATE OF o`, action, s.SourceID).Scan(&state, &fence)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = s.recordBubbleAnchors(ctx, tx, action, []string{messageID}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if state == "unknown" || state == "needs_attention" || state == "not_sent" {
		return s.Finish(ctx, action, fence, "confirmed", "partial_delivery", messageID)
	}
	return nil
}
func (s *QQStore) Recover(ctx context.Context) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `WITH stale AS (
 UPDATE outbox o SET status='unknown',outcome_code='expired_send_lease',lease_owner=NULL,lease_until=NULL FROM actions a
 WHERE a.id=o.action_id AND a.source_id=$1 AND o.status='sending' AND o.lease_until<now() RETURNING o.action_id),
 changed AS (UPDATE actions SET status='unknown' WHERE id IN(SELECT action_id FROM stale) RETURNING id)
	INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) SELECT 'system:qq','delivery_unknown','action',id::text,'expired_send_lease' FROM changed`, s.SourceID)
	if err != nil {
		return err
	}
	// No receipt ID means get_msg cannot identify the send. Text/history matching
	// is not proof (A2 replies have identical text), so preserve and flag it.
	_, err = tx.Exec(ctx, `WITH unresolved AS (
 UPDATE outbox o SET status='needs_attention',outcome_code='no_receipt_id_no_safe_lookup' FROM actions a
 WHERE a.id=o.action_id AND a.source_id=$1 AND o.status='unknown' AND o.platform_message_id IS NULL RETURNING o.action_id),
 changed AS (UPDATE actions SET status='needs_attention' WHERE id IN(SELECT action_id FROM unresolved) RETURNING id)
	INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) SELECT 'system:qq','delivery_needs_attention','action',id::text,'no_receipt_id_no_safe_lookup' FROM changed`, s.SourceID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *QQStore) Link(ctx context.Context, online bool) error {
	if online {
		_, err := s.Pool.Exec(ctx, `UPDATE qq_connection_gaps SET ended_at=now() WHERE source_id=$1 AND ended_at IS NULL`, s.SourceID)
		return err
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO qq_connection_gaps(source_id,reason) VALUES($1,'websocket_or_process_gap') ON CONFLICT DO NOTHING`, s.SourceID)
	return err
}

func QQSummary(ctx context.Context, pool *pgxpool.Pool, account string) (qq.Summary, error) {
	result := qq.Summary{States: map[string]int64{}, Recent: []qq.DeliveryStatus{}, Media: []qq.MediaObservation{}}
	rows, err := pool.Query(ctx, `SELECT o.status,count(*) FROM outbox o JOIN actions a ON a.id=o.action_id JOIN sources s ON s.id=a.source_id
	WHERE s.kind='qq_onebot11' AND s.account_id=$1 GROUP BY o.status`, account)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var state string
		var count int64
		if err = rows.Scan(&state, &count); err != nil {
			rows.Close()
			return result, err
		}
		result.States[state] = count
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	rows, err = pool.Query(ctx, `SELECT o.action_id::text,o.status,COALESCE(o.outcome_code,''),COALESCE(o.platform_message_id,''),o.created_at FROM outbox o JOIN actions a ON a.id=o.action_id JOIN sources s ON s.id=a.source_id
	WHERE s.kind='qq_onebot11' AND s.account_id=$1 ORDER BY o.created_at DESC LIMIT 20`, account)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var d qq.DeliveryStatus
		if err = rows.Scan(&d.ActionID, &d.State, &d.Code, &d.ReceiptID, &d.CreatedAt); err != nil {
			rows.Close()
			return result, err
		}
		result.Recent = append(result.Recent, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	err = pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE ended_at IS NULL),count(*) FILTER(WHERE history_state='not_backfilled') FROM qq_connection_gaps g JOIN sources s ON s.id=g.source_id WHERE s.kind='qq_onebot11' AND s.account_id=$1`, account).Scan(&result.OpenGaps, &result.UnfilledGaps)
	if err != nil {
		return result, err
	}
	rows, err = pool.Query(ctx, `SELECT segment_type,field_names,count FROM qq_media_observations o JOIN sources s ON s.id=o.source_id WHERE s.kind='qq_onebot11' AND s.account_id=$1 ORDER BY segment_type`, account)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var m qq.MediaObservation
		var fields []byte
		if err = rows.Scan(&m.Type, &fields, &m.Count); err != nil {
			return result, err
		}
		if err = json.Unmarshal(fields, &m.Fields); err != nil {
			return result, err
		}
		result.Media = append(result.Media, m)
	}
	return result, rows.Err()
}

// The final main-echo rejection can race the sender's confirmed earlier part.
// Only the fenced burst sender may promote that partial delivery to confirmed.
func deliveryFinishAllowed(current, state, code string, fenced bool) bool {
	return current == "sending" || current == "unknown" || current == "needs_attention" || (current == "not_sent" && state == "confirmed" && code == "partial_delivery" && fenced)
}

// Called only from confirmed Finish, in the same short delivery transaction.
func (s *QQStore) recordFeedDelivery(ctx context.Context, tx pgx.Tx, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO bot_feed_deliveries(source_id,feed_id,channel_kind,target_id)
 SELECT e.source_id,CASE WHEN e.kind='qq_group_open' THEN e.open_feed_id ELSE b.feed_id END,
 CASE WHEN e.kind='qq_group_open' THEN 'group_open' ELSE 'external_event' END,
 CASE WHEN th.kind='group' THEN th.group_id ELSE 'dm:'||coalesce(th.owner_id,e.actor_id) END
 FROM actions a JOIN turns tr ON tr.id=a.turn_id JOIN events e ON e.id=tr.input_event_id JOIN threads th ON th.id=e.thread_id
 LEFT JOIN bot_schedules b ON b.fired_event_id=e.id
 WHERE a.id=$1 AND e.source_id=$2 AND ((e.kind='qq_group_open' AND e.open_feed_id IS NOT NULL) OR b.feed_id IS NOT NULL)
 ON CONFLICT DO NOTHING`, action, s.SourceID)
	if err != nil {
		return err
	}
	if err = recordOpening(ctx, tx, action); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO proactive_memory_mentions(thread_id,topic_key)
 SELECT e.thread_id,m.fact_key FROM actions a JOIN events e ON e.id=a.event_id JOIN user_memories m ON m.id=e.open_memory_id WHERE a.id=$1 AND e.open_angle='group_care'
 ON CONFLICT(thread_id,topic_key) DO UPDATE SET mentioned_at=now()`, action)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE qq_group_activity g SET last_open_angle=CASE WHEN e.kind='qq_group_open' THEN e.open_angle ELSE 'life_feed' END FROM actions a JOIN turns tr ON tr.id=a.turn_id JOIN events e ON e.id=tr.input_event_id LEFT JOIN bot_schedules b ON b.fired_event_id=e.id AND b.kind='external_event' WHERE a.id=$1 AND e.source_id=$2 AND g.thread_id=e.thread_id AND ((e.kind='qq_group_open' AND e.open_angle IS NOT NULL) OR b.feed_id IS NOT NULL)`, action, s.SourceID)
	return err
}

// AcceptWithRoster retains the non-chat ingress path while admitting authorized tools.
func (s *QQStore) AcceptWithRoster(ctx context.Context, m qq.Message, p qq.Policy, roster qq.GroupRoster) (bool, error) {
	return s.accept(ctx, m, p, nil, roster)
}

func releaseUnsentFeed(ctx context.Context, tx pgx.Tx, action string) error {
	_, err := tx.Exec(ctx, `WITH failed AS (
 SELECT e.id,e.source_id,e.schedule_id FROM actions a JOIN events e ON e.id=a.event_id WHERE a.id=$1
 AND NOT EXISTS(SELECT FROM actions other JOIN outbox o ON o.action_id=other.id WHERE other.event_id=e.id AND o.status IN ('pending','sending','unknown','needs_attention','confirmed'))
 ), closed AS (UPDATE bot_schedules b SET state='failed',skip_reason='not_sent',updated_at=now() FROM failed f WHERE b.id=f.schedule_id AND b.state='firing')
 DELETE FROM bot_feed_claims c USING failed f WHERE c.source_id=f.source_id AND c.owner_kind='group_open' AND c.owner_id=f.id::text`, action)
	return err
}

func recordOpening(ctx context.Context, tx pgx.Tx, action string) error {
	_, err := tx.Exec(ctx, `WITH sent AS (
 SELECT e.source_id,e.thread_id,e.open_memory_id,e.kind,a.turn_id,o.payload#>>'{message,0,data,text}' body
 FROM actions a JOIN events e ON e.id=a.event_id LEFT JOIN outbox o ON o.action_id=a.id WHERE a.id=$1
 ), facts AS (
 SELECT s.source_id,s.thread_id,m.id,m.fact_key FROM sent s JOIN user_memories m ON m.source_id=s.source_id AND m.visibility_level='chat_shareable'
 AND (m.id=s.open_memory_id OR (m.subject='bot_self' AND m.id IN (SELECT resource_id FROM memory_dependencies WHERE kind='turn' AND derived_id=s.turn_id::text AND resource_kind='shared_fact')))
 ), keys AS (
 SELECT source_id,thread_id,'memory:'||id AS key FROM facts
 UNION SELECT source_id,thread_id,'topic:'||md5(lower(regexp_replace(fact_key,'[[:space:][:punct:]]','','g'))) FROM facts
 UNION SELECT source_id,thread_id,'topic:'||md5(lower(regexp_replace(body,'[[:space:][:punct:]]','','g'))) FROM sent WHERE kind IN ('qq_dm_open','qq_group_open') AND body<>''
 )
 INSERT INTO bot_recent_openings(source_id,thread_id,dedup_key) SELECT * FROM keys
 ON CONFLICT(source_id,dedup_key) DO UPDATE SET mentioned_at=now(),thread_id=excluded.thread_id`, action)
	return err
}
