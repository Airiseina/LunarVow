//go:build integration

package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/qq"
)

func confirmedOpening(t *testing.T, s *QQStore, thread, kind, body string) (string, string) {
	t.Helper()
	ctx := t.Context()
	event := batchEvent(t, s, thread, 1, s.Account, kind, "", "", nil)
	batch2Exec(t, s, "UPDATE threads SET next_seq=2 WHERE id=$1", thread)
	var turn, action string
	if kind != "qq_video_forward" {
		if err := s.Pool.QueryRow(ctx, `INSERT INTO turns(thread_id,input_event_id,input_watermark,status) VALUES($1,$2,1,'completed') RETURNING id::text`, thread, event).Scan(&turn); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Pool.QueryRow(ctx, `INSERT INTO actions(source_id,turn_id,event_id,thread_id,actor_account,operation,destination,payload_hash,idempotency_key,policy_revision,status)
 VALUES($1,nullif($2,'')::uuid,$3,$4,'10001','send_msg','qq','hash',$5,0,'confirmed') RETURNING id::text`, s.SourceID, turn, event, thread, "open:"+event).Scan(&action); err != nil {
		t.Fatal(err)
	}
	batch2Exec(t, s, `INSERT INTO outbox(action_id,payload_ref,payload,status,platform_message_id) VALUES($1,'payload',$2,'confirmed','99')`, action, []byte(fmt.Sprintf(`{"message":[{"type":"text","data":{"text":%q}}]}`, body)))
	batch2Exec(t, s, `INSERT INTO message_anchors(source_id,thread_id,platform_message_id,turn_id,reply_kind,action_id) VALUES($1,$2,'99',nullif($3,'')::uuid,'chat',$4)`, s.SourceID, thread, turn, action)
	return event, action
}

func TestSyntheticQuoteIngress(t *testing.T) {
	for _, kind := range []string{"qq_dm_open", "qq_group_open", "qq_schedule_fire", "qq_video_forward"} {
		t.Run(kind, func(t *testing.T) {
			s := profileAssetDB(t)
			s.Account = "10001"
			ctx := t.Context()
			p := qq.NewPolicy(s.Account, nil)
			m := anchorMessage(t, p, 100, "20001", "后面呢", "99")
			if kind == "qq_dm_open" || kind == "qq_video_forward" {
				var why string
				m, why = p.Normalize([]byte(fmt.Sprintf(`{"post_type":"message","message_type":"private","sub_type":"friend","self_id":10001,"user_id":20001,"message_id":100,"time":%d,"message":[{"type":"reply","data":{"id":"99"}},{"type":"text","data":{"text":"后面呢"}}]}`, time.Now().Unix())))
				if why != "" {
					t.Fatal(why)
				}
			}
			thread := batchThread(t, s, m.Kind)
			batch2Exec(t, s, "UPDATE threads SET logical_key=$2 WHERE id=$1", thread, m.ThreadKey)
			origin, action := confirmedOpening(t, s, thread, kind, "昨天去看海了")
			if ok, err := s.AcceptChat(ctx, m, p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); err != nil || !ok {
				t.Fatal(ok, err)
			}
			tr, err := s.ClaimTurn(ctx, "quote")
			if err != nil || tr == nil || tr.Proactive {
				t.Fatal(tr, err)
			}
			if batch2Count(t, s, `SELECT count(*) FROM qq_topic_members WHERE event_id=$1 AND topic_id=$2 AND quoted_event_id IS NULL AND quoted_action_id=$3 AND basis='reference'`, tr.Event, origin, action) != 1 {
				t.Fatal("missing action reference")
			}
			input, err := s.PrepareContext(ctx, tr)
			if err != nil {
				t.Fatal(err)
			}
			var quote, assistant bool
			for _, line := range input {
				quote = quote || strings.Contains(line.Text, "[回复 你") && strings.Contains(line.Text, `: "昨天去看海了"]`)
				assistant = assistant || line.Role == "assistant" && strings.Contains(line.Text, "昨天去看海了")
			}
			if !quote || !assistant {
				t.Fatal(quote, assistant, input)
			}
		})
	}
}

func TestOpeningDedupDelivery(t *testing.T) {
	for _, stage := range []string{"finish", "claim"} {
		t.Run(stage, func(t *testing.T) {
			s := profileAssetDB(t)
			ctx := t.Context()
			group := openingGroup(t, s)
			dm := batchThread(t, s, "dm")
			const prior = "刚把崩3新年签到领完 就出了点材料 这福气也是没谁了"
			seed := func() { confirmedOpening(t, s, dm, "qq_dm_open", prior) }
			if stage == "finish" {
				seed()
			}
			feed := openingFeed(t, s, "duplicate")
			event := openingEvent(t, s, group, "qq_group_open", "life_feed", &feed)
			batch2Exec(t, s, `INSERT INTO bot_feed_claims(source_id,feed_key,feed_id,owner_kind,owner_id) SELECT source_id,bot_feed_key(f),id,'group_open',$2 FROM bot_life_feeds f WHERE id=$1`, feed, event.Event)
			tr, err := s.ClaimTurn(ctx, "dedup", true)
			if err != nil || tr == nil {
				t.Fatal(tr, err)
			}
			input, err := s.PrepareContext(ctx, tr)
			if err != nil || len(input) == 0 {
				t.Fatal(err)
			}
			for _, m := range input {
				if strings.Contains(m.Text, "崩3") {
					t.Fatal("DM leaked")
				}
			}
			p := qq.NewPolicy(s.Account, nil)
			if err = s.FinishTurn(ctx, tr, "刚把崩3新年签到领完 出了点材料 这福气也是没谁了", "", p); err != nil {
				t.Fatal(err)
			}
			if stage == "claim" {
				seed()
				if d, err := s.Claim(ctx, "send", p); err != nil || d != nil {
					t.Fatal(d, err)
				}
				if batch2Count(t, s, `SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE a.event_id=$1 AND o.outcome_code='recent_opening' AND o.status='cancelled' AND a.status='rejected'`, event.Event) != 1 {
					t.Fatal("claim not cancelled")
				}
			} else if batch2Count(t, s, `SELECT count(*) FROM turns WHERE id=$1 AND outcome_code='recent_opening' AND NOT EXISTS(SELECT FROM actions WHERE turn_id=$1)`, tr.ID) != 1 {
				t.Fatal("duplicate enqueued")
			}
			if batch2Count(t, s, "SELECT count(*) FROM bot_feed_claims") != 0 {
				t.Fatal("feed retained")
			}
		})
	}
}

func TestOpeningHistoryAndScheduleExceptions(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	dm := batchThread(t, s, "dm")
	const body = "刚补完鸟笼后半段 智树那句我直接绷不住"
	confirmedOpening(t, s, dm, "qq_dm_open", body)
	confirmedOpening(t, s, batchThread(t, s, "dm"), "qq_dm_open", "别人的私聊")
	confirmedOpening(t, s, batchThread(t, s, "group"), "qq_group_open", "公开群话题")
	open := openingEvent(t, s, dm, "qq_dm_open", "", nil)
	batch2Exec(t, s, "INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'20001',90)", s.SourceID)
	batch2Exec(t, s, "UPDATE events SET actor_id='20001' WHERE id=$1", open.Event)
	open, err := s.ClaimTurn(ctx, "dm-open", true)
	if err != nil || open == nil {
		t.Fatal(open, err)
	}
	history, err := s.readChatHistory(ctx, open, 0)
	if err != nil || len(history.messages) != 1 || !strings.Contains(history.messages[0].Text, "你之前已发过（严禁重复相同或相近话题/措辞）：assistant "+body) {
		t.Fatal(history, err)
	}
	input, err := s.PrepareContext(ctx, open)
	var note string
	for _, m := range input {
		note += m.Text
	}
	if err != nil || !strings.Contains(note, body) || !strings.Contains(note, "公开群话题") || strings.Contains(note, "别人的私聊") {
		t.Fatal(note, err)
	}
	if err = s.FinishTurn(ctx, open, body+"\n你昨天发的我后来加载出来了 才补上", "", qq.NewPolicy(s.Account, nil)); err != nil {
		t.Fatal(err)
	}
	if batch2Count(t, s, "SELECT count(*) FROM turns WHERE id=$1 AND outcome_code='recent_opening'", open.ID) != 1 {
		t.Fatal("same-thread duplicate enqueued")
	}
	for i, kind := range []string{"self_timer", "external_event", "reminder", "festival", "birthday"} {
		event := batchEvent(t, s, dm, i+3, s.Account, "qq_schedule_fire", "", "", nil)
		batch2Exec(t, s, `INSERT INTO bot_schedules(source_id,kind,target_kind,target_id,created_by,fire_at,expires_at,context_summary,visibility_level,fired_event_id,dedup_key) VALUES($1,$2,'dm','20001','bot',now(),now()+interval '1 hour','约定','private_only',$3,$2)`, s.SourceID, kind, event)
		tx, err := s.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		duplicate, err := s.isRecentProactiveDuplicate(ctx, tx, event, dm, body+"\n你昨天发的我后来加载出来了 才补上")
		_ = tx.Rollback(ctx)
		if err != nil || duplicate != (kind == "self_timer" || kind == "external_event") {
			t.Fatal(kind, duplicate, err)
		}
	}
}
