package store

import (
	"lunarvow/internal/calendar"
	"lunarvow/internal/memory"
	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGroupOpeningWeatherOnlyForWeatherAngleAndSingleStateLines(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/v1/search" {
			w.Write([]byte(`{"results":[{"latitude":30.2,"longitude":120.1}]}`))
			return
		}
		w.Write([]byte(`{"current":{"temperature_2m":12.5,"weather_code":61}}`))
	}))
	defer server.Close()
	s := &QQStore{Weather: &calendar.Weather{Client: server.Client(), BaseURL: server.URL, GeoBaseURL: server.URL}}
	now := time.Now()
	for _, angle := range []string{"life_feed", "group_care", "weather_time"} {
		state := s.groupOpeningState(t.Context(), angle, "杭州", now, "此刻状态：刚刷到新鲜事")
		for _, line := range []string{"此刻状态："} {
			if strings.Count(state, line) != 1 {
				t.Fatal("repeated or missing state line", angle, line, state)
			}
		}
		if angle != "weather_time" {
			if calls.Load() != 0 || strings.Contains(state, "Open-Meteo") {
				t.Fatal("weather leaked into other angle", angle, calls.Load(), state)
			}
		} else if calls.Load() != 2 || !strings.Contains(state, "12.5°C") {
			t.Fatal("weather angle lost weather", state, calls.Load())
		}
	}
}

func TestScheduledGroupRelationshipUsesGroupOnlyWithoutHuman(t *testing.T) {
	p := prompt.DefaultPersona()
	for _, tc := range []struct {
		kind, actor string
		high        bool
	}{{"qq_group_open", "bot", true}, {"qq_schedule_fire", "bot", true}, {"qq_schedule_fire", "human", false}} {
		c := &model.ChatContext{Group: true, Score: 90, ActorScore: 5}
		scheduledRelationship(c, &Turn{EventKind: tc.kind, Message: qq.Message{Actor: tc.actor}}, "bot")
		got := p.Relationship(true, c.Score, c.ActorFriend, c.ActorScore)
		if (got == p.AffinityHigh) != tc.high {
			t.Fatal(tc, got)
		}
	}
}
func TestOpeningAnglesRequireMaterial(t *testing.T) {
	if chooseOpenAngle("", false, false, false) != "" || chooseOpenAngle("", true, true, true) != "life_feed" || chooseOpenAngle("life_feed", true, true, false) != "group_care" {
		t.Fatal("opening priority")
	}
	a, b, c, d := moodBaseline(time.Now())
	for h := range 24 {
		w, x, y, z := moodBaseline(time.Now().Add(time.Duration(h) * time.Hour))
		if a != w || b != x || c != y || d != z {
			t.Fatal("circadian mood")
		}
	}
}
func TestReasonAgeIndependentOfMoodUpdates(t *testing.T) {
	now := time.Now()
	st := MoodState{Reason: "旧原因", ReasonUpdatedAt: now.Add(-7 * time.Hour), UpdatedAt: now, HalfLifeMinutes: 180}
	if got := DecayMood(st, now); got.Reason != "" || nullableMoodReasonTime(got) != nil {
		t.Fatal(got)
	}
	st.ReasonUpdatedAt = now.Add(-time.Hour)
	if got := DecayMood(st, now); got.Reason == "" || !got.ReasonUpdatedAt.Equal(st.ReasonUpdatedAt) {
		t.Fatal(got)
	}
}
func TestPublicFeedLinksAndCanonicalDedup(t *testing.T) {
	for _, raw := range []string{"file:///etc/passwd", "https://user:pass@example.com/x", "http://127.0.0.1/", "http://10.2.3.4/", "http://[::1]/", "http://169.254.169.254/", "http://localhost/", "http://service.internal/"} {
		if PublicFeedURL(raw) {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{"https://example.com/x?a=1", "http://news.example.org/a"} {
		if !PublicFeedURL(raw) {
			t.Fatal(raw)
		}
	}
	a := CanonicalFeedURL("https://EXAMPLE.com/story/?b=2&utm_source=test&a=1&spm=abc#here")
	b := CanonicalFeedURL("https://example.com/story?a=1&b=2&ref=share")
	if a != b || a != "https://example.com/story?a=1&b=2" {
		t.Fatal(a, b)
	}
	if text := lifeFeedContext("标题", "file:///bad", "摘要", "感想", false); strings.Contains(text, "file:") {
		t.Fatal(text)
	}
	f := memory.Fact{Subject: "bot_self", Body: "真实摘要", Key: "标题", SourceURL: "https://example.com/source"}
	if line := memoryFactLine(f, "20001"); !strings.Contains(line, f.SourceURL) {
		t.Fatal(line)
	}
	f.Subject = "20001"
	if strings.Contains(memoryFactLine(f, "20001"), f.SourceURL) {
		t.Fatal("other memory format changed")
	}
}
func TestFeedGroupRankingPrefersRelevantPublicContext(t *testing.T) {
	groups := []feedGroup{{ID: "highest", Affinity: 100, Text: "coffee cake lunch"}, {ID: "matched", Affinity: 70, Text: "postgres database indexing query"}, {ID: "other", Affinity: 90, Text: "music guitar"}}
	got := rankFeedGroups("postgres database", groups)
	if len(got) != 1 || got[0].ID != "matched" {
		t.Fatal(got)
	}
	got = rankFeedGroups("astronomy", groups)
	if len(got) != 0 {
		t.Fatal(got)
	}
}

func TestFeedKeyAndStoppedInterests(t *testing.T) {
	for _, tc := range []struct{ bv, aid, url, want string }{{"BV1", "2", "x", "bvid:BV1"}, {"", "2", "x", "aid:2"}, {"", "", "x", "url:x"}, {"", "", "", "feed:3"}} {
		if got := feedDedupKey(3, tc.bv, tc.aid, tc.url); got != tc.want {
			t.Fatal(got)
		}
	}
	got := rankFeedGroups("原神", []feedGroup{{ID: "a", Text: "不再玩原神"}, {ID: "b", Text: "原神已退坑"}, {ID: "c", Text: "在玩原神"}})
	if len(got) != 1 || got[0].ID != "c" {
		t.Fatal(got)
	}
	if text := lifeFeedContext("标题", "", "不应复述", "笑死", true); strings.Contains(text, "不应复述") || !strings.Contains(text, "封面") {
		t.Fatal(text)
	}
}
