//go:build integration

package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

func anchorMessage(t *testing.T, p qq.Policy, id int, actor, body, quote string, at ...string) qq.Message {
	t.Helper()
	segments := []qq.Segment{{Type: "text", Data: map[string]string{"text": body}}}
	for _, target := range at {
		segments = append(segments, qq.Segment{Type: "at", Data: map[string]string{"qq": target}})
	}
	if quote != "" {
		segments = append(segments, qq.Segment{Type: "reply", Data: map[string]string{"id": quote}})
	}
	raw, err := json.Marshal(map[string]any{"post_type": "message", "message_type": "group", "sub_type": "normal",
		"self_id": p.Account, "group_id": "30001", "user_id": actor, "message_id": id, "time": time.Now().Unix(),
		"sender": map[string]string{"card": "啊这这."}, "message": segments})
	if err != nil {
		t.Fatal(err)
	}
	m, reason := p.Normalize(raw)
	if reason != "" {
		t.Fatal(reason)
	}
	return m
}

func TestAllBubbleAnchorsResolveOneActionAndTopic(t *testing.T) {
	for _, mode := range []string{"synchronous", "part-before-finish", "part-after-finish", "late-unknown", "late-rejected", "part-before-timeout"} {
		t.Run(mode, func(t *testing.T) {
			s := profileAssetDB(t)
			s.Account = "10001"
			ctx := t.Context()
			p := qq.NewPolicy(s.Account, nil)
			accept := func(m qq.Message) {
				t.Helper()
				if ok, err := s.AcceptChat(ctx, m, p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); err != nil || !ok {
					t.Fatal("accept", ok, err)
				}
			}
			accept(anchorMessage(t, p, 1, "20001", "原始问题", "", p.Account))
			turn, err := s.ClaimTurn(ctx, "anchor-test")
			if err != nil || turn == nil {
				t.Fatal("claim", turn, err)
			}
			if err = s.FinishTurn(ctx, turn, "第一条\n第二条\n第三条", "", p); err != nil {
				t.Fatal(err)
			}
			d, err := s.Claim(ctx, "anchor-send", p)
			if err != nil || d == nil {
				t.Fatal("delivery", d, err)
			}
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			if mode == "part-before-finish" || mode == "part-before-timeout" {
				check(s.RecordBubbleReceipt(ctx, d.ActionID, "90001"))
				var status string
				check(s.Pool.QueryRow(ctx, "SELECT status FROM outbox WHERE action_id=$1", d.ActionID).Scan(&status))
				if status != "sending" {
					t.Fatal("part prematurely finished burst", status)
				}
			}
			switch mode {
			case "synchronous":
				bubbleIDs := []string{"90001", "90002", "90003", "caller-owned"}
				check(s.Finish(ctx, d.ActionID, d.Fence, "confirmed", "receipt", "90003", bubbleIDs[:3]...))
				if bubbleIDs[3] != "caller-owned" {
					t.Fatal("Finish modified the caller's bubble slice", bubbleIDs)
				}
			case "late-unknown", "part-before-timeout":
				check(s.Finish(ctx, d.ActionID, d.Fence, "unknown", "receipt_not_observed", ""))
			case "late-rejected":
				check(s.Finish(ctx, d.ActionID, 0, "not_sent", "platform_rejected", ""))
			default:
				check(s.Finish(ctx, d.ActionID, d.Fence, "confirmed", "receipt", "90003"))
			}
			for _, id := range []string{"90001", "90002", "90003", "90001"} {
				check(s.RecordBubbleReceipt(ctx, d.ActionID, id))
			}
			check(s.Finish(ctx, d.ActionID, d.Fence, "confirmed", "receipt", "90003", "90001", "90002"))
			var count int
			check(s.Pool.QueryRow(ctx, "SELECT count(*) FROM message_anchors WHERE action_id=$1", d.ActionID).Scan(&count))
			if count != 3 {
				t.Fatal("missing or repeated anchors", count)
			}
			check(s.Pool.QueryRow(ctx, "SELECT count(*) FROM affinity_ledger WHERE source_id=$1 AND change_reason='interaction'", s.SourceID).Scan(&count))
			if count != 2 {
				t.Fatal("bubble receipts changed single group/friend settlement", count)
			}
			for i, receipt := range []string{"90001", "90002", "90003"} {
				accept(anchorMessage(t, p, i+2, "20002", "引用这条", receipt, p.Account))
				var event, action, topic string
				check(s.Pool.QueryRow(ctx, `SELECT e.id::text,tm.quoted_action_id::text,tm.topic_id::text FROM events e JOIN qq_messages q ON q.event_id=e.id
 JOIN qq_topic_members tm ON tm.event_id=e.id WHERE e.source_id=$1 AND q.platform_message_id=$2`, s.SourceID, fmt.Sprint(i+2)).Scan(&event, &action, &topic))
				if action != d.ActionID || topic != turn.topic.topicID {
					t.Fatal("bubble reference lost topology", receipt, action, topic)
				}
				social, err := loadSocialContext(ctx, s.Pool, s.SourceID, turn.Thread, s.Account, []string{event}, nil)
				check(err)
				if !social[event].QuoteBot || social[event].QuoteActor != s.Account {
					t.Fatal("bubble was not recognized as reply_to_bot", receipt, social[event])
				}
			}
		})
	}
}

func TestChatProjectionCleansOnlyPollutedAssistantRows(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	p := qq.NewPolicy(s.Account, nil)
	put := func(id int, body string) *Turn {
		t.Helper()
		m := anchorMessage(t, p, id, "20001", body, "", p.Account)
		if _, err := s.AcceptChat(ctx, m, p, ChatIngress{}); err != nil {
			t.Fatal(err)
		}
		turn, err := s.ClaimTurn(ctx, "projection-test")
		if err != nil || turn == nil {
			t.Fatal(turn, err)
		}
		return turn
	}
	for i, text := range []string{"新回复", "[你回复 啊这这.]: 旧污染回复"} {
		turn := put(i+1, "问你个问题")
		if err := s.FinishTurn(ctx, turn, text, "", p); err != nil {
			t.Fatal(err)
		}
		d, err := s.Claim(ctx, "projection-send", p)
		if err != nil || d == nil {
			t.Fatal(d, err)
		}
		if err = s.Finish(ctx, d.ActionID, d.Fence, "confirmed", "receipt", fmt.Sprint(91001+i)); err != nil {
			t.Fatal(err)
		}
	}
	turn := put(3, "[你回复 啊这这.]: 用户原话")
	history, err := s.readChatHistory(ctx, turn, 0)
	if err != nil {
		t.Fatal(err)
	}
	var assistants []string
	for _, m := range history.messages {
		if m.Role == "assistant" {
			assistants = append(assistants, m.Text)
		}
	}
	if strings.Join(assistants, "|") != "新回复|旧污染回复" || !strings.Contains(history.triggerText, "[你回复 啊这这.]: 用户原话") {
		t.Fatal("read projection changed the wrong rows", history.messages)
	}
	var original string
	if err := s.Pool.QueryRow(ctx, `SELECT o.payload#>>'{message,0,data,text}' FROM outbox o JOIN actions a ON a.id=o.action_id
 WHERE a.source_id=$1 AND o.platform_message_id='91002'`, s.SourceID).Scan(&original); err != nil || original != "[你回复 啊这这.]: 旧污染回复" {
		t.Fatal("immutable ledger changed", original, err)
	}
	got := model.AssembleChat(prompt.DefaultPersona(), "", history.messages)
	if len(got) != 6 || got[2].Role != "assistant" || got[4].Role != "assistant" || got[5].Role != "user" {
		t.Fatal("direct mode lost real multi-turn roles", got)
	}
}

func TestMemoryMentionContextUsesTriggerEventInsteadOfCollidingText(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	p := qq.NewPolicy(s.Account, nil)
	for _, actor := range []string{"20001", "20002", "20003"} {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,$2,85)`, s.SourceID, actor); err != nil {
			t.Fatal(err)
		}
	}
	var thread, trigger string
	for i, tc := range []struct{ actor, text, target string }{
		{"20002", "先说句话", "10001"}, {"20003", "换个话题", "10001"},
		{"20001", "同样的话", "20002"}, {"20001", "同样的话", "20003"},
	} {
		m := anchorMessage(t, p, i+1, tc.actor, tc.text, "", s.Account, tc.target)
		if _, err := s.AcceptChat(ctx, m, p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); err != nil {
			t.Fatal(err)
		}
		var event string
		if err := s.Pool.QueryRow(ctx, "SELECT id::text,thread_id::text FROM events WHERE source_id=$1 AND dedup_key=$2", s.SourceID, m.DedupKey).Scan(&event, &thread); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			trigger = event
		}
	}
	for _, tc := range []struct{ actor, level, body string }{
		{"20002", "chat_shareable", "PEER_A_PUBLIC"}, {"20003", "chat_shareable", "PEER_B_PUBLIC"}, {"20002", "private_only", "PRIVATE_CANARY"},
	} {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,visibility_level,external_allowed,admin_curated)
 VALUES($1,$2,$3,$4,$4,'GROUP_ONLY',$5,true,true)`, s.SourceID, thread, tc.actor, tc.body, tc.level); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ event, query, want string }{
		{trigger, "同样的话", "PEER_A_PUBLIC"}, {trigger, "结合上下文改写的检索语句", "PEER_A_PUBLIC"},
		{trigger, "", "PEER_A_PUBLIC"}, {"", "同样的话", "PEER_B_PUBLIC"},
	} {
		args := scopeArgs(AccessScope{Source: s.SourceID, Thread: thread, Actor: "20001", Kind: "group", Group: "30001", Event: tc.event}, tc.query)
		var body string
		if err := s.Pool.QueryRow(ctx, authorizedFacts+`SELECT coalesce(string_agg(full_body,'|'),'') FROM permitted`, args...).Scan(&body); err != nil {
			t.Fatal(err)
		}
		if body != tc.want {
			t.Fatal("crossed speaker or private-memory boundary", tc, body)
		}
	}
}

func TestSocialProjectionUsesOneDuplicateNameMap(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	p := qq.NewPolicy(s.Account, nil)
	var event, thread string
	for i, actor := range []string{"20001", "20002", "20001"} {
		m := anchorMessage(t, p, i+1, actor, "你说的是什么", "", p.Account)
		if i == 2 {
			m.ReplyID = "2"
			m.Segments = append(m.Segments, qq.Segment{Type: "at", Data: map[string]string{"qq": "20002", "name": "错误协议名"}},
				qq.Segment{Type: "at", Data: map[string]string{"qq": "20003", "name": " 临时名\n"}})
		}
		if _, err := s.AcceptChat(ctx, m, p, ChatIngress{}); err != nil {
			t.Fatal(err)
		}
		if err := s.Pool.QueryRow(ctx, "SELECT id::text,thread_id::text FROM events WHERE source_id=$1 AND dedup_key=$2", s.SourceID, m.DedupKey).Scan(&event, &thread); err != nil {
			t.Fatal(err)
		}
	}
	social, err := loadSocialContext(ctx, s.Pool, s.SourceID, thread, s.Account, []string{event}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := social[event]
	if c.Speaker != "啊这这.·0001" || displayMember(c.Names, c.QuoteActor) != "啊这这.·0002" || displayMember(c.Names, "20003") != "临时名" {
		t.Fatal("speaker, quote or protocol fallback disagreed", c)
	}
	text := renderSocial("你说的是什么", c, true)
	if !strings.Contains(text, "[回复 啊这这.·0002") || !strings.Contains(text, "@啊这这.·0002") || strings.Contains(text, "错误协议名") {
		t.Fatal(text)
	}
	turn := &Turn{Event: event, Thread: thread, Watermark: 3, Message: qq.Message{Kind: "group", Actor: "20001"}, received: time.Now()}
	history, err := s.readChatHistory(ctx, turn, 0)
	if err != nil || history.triggerSpeaker != c.Speaker || !strings.Contains(history.messages[len(history.messages)-1].Text, "[啊这这.·0001 ") {
		t.Fatal("header name differed from social names", history, err)
	}
	turn.Proactive = true
	history, err = s.readChatHistory(ctx, turn, 0)
	if err != nil || !strings.Contains(history.messages[len(history.messages)-1].Text, "实际对象：@你 / @啊这这.·0002 / @临时名 / 回复啊这这.·0002") {
		t.Fatal("observed timeline lost addressed members", history, err)
	}
}
