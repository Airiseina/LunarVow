//go:build integration

package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"lunarvow/internal/qq"
)

func TestChatToolIngressGatesAndIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, kind              string
		friend                  bool
		score, groupScore       int
		mentioned, muted, grant bool
		want                    int
	}{
		{"dm", "dm", true, 60, 0, false, false, true, 1},
		{"not-granted", "dm", true, 85, 0, false, false, false, 0},
		{"negative-actor", "dm", true, -1, 0, false, false, true, 0},
		{"low-friend", "dm", true, 59, 0, false, false, true, 0},
		{"non-friend", "group", false, 85, 85, false, false, true, 0},
		{"temporary", "temp", false, 85, 0, false, false, true, 0},
		{"low-group-unmentioned", "group", true, 85, 5, false, false, true, 0},
		{"low-group-mentioned", "group", true, 85, 5, true, false, true, 1},
		{"high-group-unmentioned", "group", true, 85, 85, false, false, true, 1},
		{"high-group-mentioned", "group", true, 85, 85, true, false, true, 1},
		{"muted", "group", true, 85, 85, true, true, true, 0},
		{"negative-group", "group", true, 85, -1, true, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := profileAssetDB(t)
			s.Account = "10001"
			ctx := t.Context()
			p := qq.NewPolicy(s.Account, nil)
			if _, err := s.Pool.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'20001',$2)`, s.SourceID, tc.score); err != nil {
				t.Fatal(err)
			}
			plugin := ExternalPlugins{Pool: s.Pool, SourceID: s.SourceID}
			grants := []string{}
			if tc.grant {
				grants = []string{"chat_tool"}
			}
			manifest := ExternalManifest{PluginID: "demo", Name: "demo", Version: "1", Mode: "http", ChatTriggers: []PluginChatTrigger{{ID: "identify", Aliases: []string{"#这是什么鸡"}, AllowDM: true, AllowGroup: true, RequireImage: true}}}
			if _, err := plugin.CreatePlugin(ctx, manifest, "", grants); err != nil {
				t.Fatal(err)
			}
			if err := plugin.Operate(ctx, "demo", "enable", "admin"); err != nil {
				t.Fatal(err)
			}
			m := qq.Message{Account: s.Account, Kind: tc.kind, Actor: "20001", MessageID: "99", Text: " #这是什么鸡 参数 ", DedupKey: "chat-tool", OccurredAt: time.Now(), Mentioned: tc.mentioned}
			m.ThreadKey = "qq:10001:" + tc.kind + ":20001"
			if tc.kind == "group" {
				m.Group = "30001"
				m.ThreadKey = "qq:10001:group:30001"
				m.Observed = !tc.mentioned
			}
			var thread string
			if err := s.Pool.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id,group_id) VALUES($1,$2,NULLIF($3,''),NULLIF($4,'')) RETURNING id::text`, m.ThreadKey, m.Kind, owner(m), m.Group).Scan(&thread); err != nil {
				t.Fatal(err)
			}
			if tc.kind == "group" {
				if _, err := s.Pool.Exec(ctx, `INSERT INTO qq_group_activity(thread_id,score,seed_pending,muted_until) VALUES($1,$2,false,CASE WHEN $3 THEN now()+interval '1 hour' END)`, thread, tc.groupScore, tc.muted); err != nil {
					t.Fatal(err)
				}
			}
			wakes := 0
			s.OnChatToolWake = func() {
				wakes++
				var count int
				if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM plugin_chat_jobs WHERE source_id=$1`, s.SourceID).Scan(&count); err != nil || count != 1 {
					t.Error("wake before commit", count, err)
				}
			}
			if _, err := s.AcceptChat(ctx, m, p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: tc.friend}}); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM plugin_chat_jobs WHERE source_id=$1`, s.SourceID).Scan(&count); err != nil || count != tc.want {
				t.Fatal(count, tc.want, err)
			}
			if wakes != tc.want {
				t.Fatal("wake count", wakes)
			}
			if tc.want == 1 {
				for _, table := range []string{"events", "qq_messages", "qq_topic_members", "turns", "jobs", "actions", "outbox"} {
					if err := s.Pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s", table)).Scan(&count); err != nil || count != 0 {
						t.Fatal("tool polluted", table, count, err)
					}
				}
				for range 2 {
					if ok, err := s.AcceptChat(ctx, m, p, ChatIngress{}); err != nil || ok {
						t.Fatal("replay", ok, err)
					}
				}
				job, err := s.ClaimChatToolJob(ctx, "worker", 210*time.Second)
				if err != nil || job == nil || job.Text != "参数" || !job.RequireImage {
					t.Fatal(job, err)
				}
				other, err := s.ClaimChatToolJob(ctx, "worker2", 210*time.Second)
				if err != nil || other != nil {
					t.Fatal("duplicate claim", other, err)
				}
				if _, err = s.Pool.Exec(ctx, `UPDATE plugin_chat_jobs SET lease_until=now()-interval '1 second' WHERE id=$1`, job.ID); err != nil {
					t.Fatal(err)
				}
				if next, err := s.ClaimChatToolJob(ctx, "worker3", 210*time.Second); err != nil || next != nil {
					t.Fatal(next, err)
				}
				var state, code string
				if err = s.Pool.QueryRow(ctx, `SELECT state,error_code FROM plugin_chat_jobs WHERE id=$1`, job.ID).Scan(&state, &code); err != nil || state != "failed" || code != "lease_expired" {
					t.Fatal(state, code, err)
				}
			} else if tc.name == "low-friend" || tc.name == "not-granted" {
				// Gate misses remain ordinary chats without a special affinity response.
				if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE source_id=$1`, s.SourceID).Scan(&count); err != nil || count != 1 {
					t.Fatal("did not fall through", count, err)
				}
			}
		})
	}
}

func TestPluginChatManifestRoundTrip(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	plugins := ExternalPlugins{Pool: s.Pool, SourceID: s.SourceID}
	m := ExternalManifest{PluginID: "chat", Name: "chat", Version: "1", Mode: "http"}
	if _, err := plugins.CreatePlugin(ctx, m, "", nil); err != nil {
		t.Fatal(err)
	}
	p, err := plugins.Plugin(ctx, m.PluginID)
	if err != nil || p.ChatTriggers == nil || len(p.ChatTriggers) != 0 {
		t.Fatal(p.ChatTriggers, err)
	}
	m.ChatTriggers = []PluginChatTrigger{{ID: "test", Aliases: []string{"#test"}, AllowDM: true}}
	if err = plugins.UpdateManifest(ctx, m, map[string]any{}, p.ConfigVersion); err != nil {
		t.Fatal(err)
	}
	p, err = plugins.Plugin(ctx, m.PluginID)
	if err != nil || len(p.ChatTriggers) != 1 {
		t.Fatal(p.ChatTriggers, err)
	}
	list, err := plugins.List(ctx)
	if err != nil || len(list) != 1 || len(list[0].ChatTriggers) != 1 {
		t.Fatal(list, err)
	}
	m.ChatTriggers = nil
	if _, err = plugins.Register(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	p, err = plugins.Plugin(ctx, m.PluginID)
	if err != nil || p.ChatTriggers == nil || len(p.ChatTriggers) != 0 {
		t.Fatal(p.ChatTriggers, err)
	}
}

func TestChatToolQuoteScopeAndCompletion(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	if _, err := s.Pool.Exec(ctx, `UPDATE sources SET account_id=$2 WHERE id=$1`, s.SourceID, s.Account); err != nil {
		t.Fatal(err)
	}
	p := qq.NewPolicy(s.Account, nil)
	image := []qq.Segment{{Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/quoted"}}}
	threads := []string{}
	for i, group := range []string{"30001", "30002"} {
		m := qq.Message{Account: s.Account, Kind: "group", Group: group, Actor: "20001", ThreadKey: "qq:10001:group:" + group, MessageID: "88", DedupKey: group, Text: "图片", Segments: image, Mentioned: true, OccurredAt: time.Now()}
		if _, err := s.AcceptChat(ctx, m, p, ChatIngress{}); err != nil {
			t.Fatal(err)
		}
		var thread, event string
		if err := s.Pool.QueryRow(ctx, `SELECT thread_id::text,id::text FROM events WHERE source_id=$1 AND dedup_key=$2`, s.SourceID, group).Scan(&thread, &event); err != nil {
			t.Fatal(err)
		}
		threads = append(threads, thread)
		if i == 0 {
			if _, err := s.Pool.Exec(ctx, `INSERT INTO conversation_messages_cold(event_id,text_body,segments) SELECT event_id,text_body,segments FROM qq_messages WHERE event_id=$1`, event); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Pool.Exec(ctx, `UPDATE qq_messages SET segments='[]',text_body='' WHERE event_id=$1`, event); err != nil {
				t.Fatal(err)
			}
		}
	}
	segments, found, err := s.FindQuotedMessageSegments(ctx, threads[0], "88")
	if err != nil || !found || len(segments) != 1 || segments[0].Data["url"] != "https://gchat.qpic.cn/quoted" {
		t.Fatal(segments, found, err)
	}
	if _, found, err = s.FindQuotedMessageSegments(ctx, threads[0], "99"); err != nil || found {
		t.Fatal(found, err)
	}
	foreign := *s
	foreign.SourceID = "00000000-0000-0000-0000-000000000000"
	if _, found, err = foreign.FindQuotedMessageSegments(ctx, threads[0], "88"); err != nil || found {
		t.Fatal("cross-source quote", found, err)
	}
	if _, err = s.Pool.Exec(ctx, `UPDATE qq_group_activity SET muted_until=now()+interval '1 hour' WHERE thread_id=$1`, threads[0]); err != nil {
		t.Fatal(err)
	}
	if muted, err := s.GroupMuted(ctx, threads[0]); err != nil || !muted {
		t.Fatal(muted, err)
	}
	if muted, err := s.GroupMuted(ctx, threads[1]); err != nil || muted {
		t.Fatal(muted, err)
	}
	plugins := ExternalPlugins{Pool: s.Pool, SourceID: s.SourceID}
	if _, err = plugins.CreatePlugin(ctx, ExternalManifest{PluginID: "job", Name: "job", Version: "1", Mode: "http"}, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Pool.Exec(ctx, `INSERT INTO plugin_chat_jobs(source_id,plugin_id,trigger_id,thread_id,dedup_key,chat_kind,group_id,actor_id,platform_message_id) VALUES($1,'job','test',$2,'finish','group','30001','20001','99')`, s.SourceID, threads[0]); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimChatToolJob(ctx, "finisher", 210*time.Second)
	if err != nil || job == nil {
		t.Fatal(job, err)
	}
	if err = s.CompleteChatToolJob(ctx, job.ID, "completed", "结果", "1234", ""); err != nil {
		t.Fatal(err)
	}
	var state, text, receipt string
	if err = s.Pool.QueryRow(ctx, `SELECT state,result_text,receipt_id FROM plugin_chat_jobs WHERE id=$1`, job.ID).Scan(&state, &text, &receipt); err != nil || state != "completed" || text != "结果" || receipt != "1234" {
		t.Fatal(state, text, receipt, err)
	}
}
