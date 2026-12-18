package transport

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"lunarvow/internal/app"
	"lunarvow/internal/gateway"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/store"
)

type gatewayFixture struct {
	*gateway.Hub
	p                              store.GatewayPlatform
	disconnected, refreshed, reset string
	revision                       int64
}

func (f *gatewayFixture) ListGatewayPlatforms(context.Context) ([]store.GatewayPlatform, error) {
	return []store.GatewayPlatform{f.p}, nil
}
func (f *gatewayFixture) GetGatewayPlatformByID(context.Context, string) (store.GatewayPlatform, error) {
	return f.p, nil
}
func (f *gatewayFixture) CreateGatewayPlatform(_ context.Context, p store.GatewayPlatform, token string) (store.GatewayPlatform, error) {
	p.ID, p.SourceID, p.TokenHash = "registry", "source", store.GatewayTokenHash(token)
	f.p = p
	return p, nil
}
func (f *gatewayFixture) RotateGatewayPlatformToken(_ context.Context, id, token string) error {
	f.p.TokenHash = store.GatewayTokenHash(token)
	return nil
}
func (f *gatewayFixture) UpdateGatewayPlatformGrants(_ context.Context, id string, g []string, on bool) error {
	f.p.GrantedCapabilities = g
	f.p.Enabled = on
	return nil
}
func (f *gatewayFixture) UpdateGatewayPlatformSettings(_ context.Context, id string, s store.GatewayPlatformSettings, name *string) error {
	if id == "source" {
		f.p.Settings = s
		if name != nil {
			f.p.DisplayName = *name
		}
	}
	return nil
}
func (f *gatewayFixture) DisableGatewayPlatform(context.Context, string) error {
	f.p.Enabled = false
	return nil
}
func (f *gatewayFixture) OnlineStatus(id string) bool { return id == "source" }
func (f *gatewayFixture) Disconnect(id, reason string) error {
	f.disconnected = id + "/" + reason
	return nil
}
func (f *gatewayFixture) RefreshGrants(_ context.Context, id string) error {
	f.refreshed = id
	return nil
}
func (f *gatewayFixture) ResetCircuit(_ context.Context, id, bucket string, rev int64) error {
	f.reset = id + "/" + bucket
	f.revision = rev
	return nil
}

func TestGatewayAdmin(t *testing.T) {
	f := &gatewayFixture{}
	status := "skipped_offline"
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.Default(), Options{Gateway: &GatewayAdmin{Store: f, Hub: f, BrowseNow: func(ctx context.Context, id string) (scheduler.GatewayBrowseSummary, error) {
		deadline, ok := ctx.Deadline()
		if id != "registry" || !ok || time.Until(deadline) < 25*time.Second {
			t.Fatal("browse id or timeout")
		}
		return scheduler.GatewayBrowseSummary{Status: status}, nil
	}}})
	const base = "/api/admin/gateway/platforms"
	const item = base + "/registry"
	csrf := ""
	basic := false
	request := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if basic {
			req.SetBasicAuth("admin", "test-password")
		}
		req.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d", method, path, w.Code, want)
		}
		return w.Body.String()
	}
	request("GET", base, "", 401)
	basic = true
	request("POST", base, "{}", 403)
	var session struct {
		Token string `json:"csrf_token"`
	}
	json.Unmarshal([]byte(request("GET", "/api/auth/session", "", 200)), &session)
	csrf = session.Token
	for _, v := range []string{`{"platform":"A","protocol":"channel.v1","account_id":"1"}`, `{"platform":"test","protocol":"bad","account_id":"1"}`, `{"platform":"test","protocol":"channel.v1","account_id":" "}`} {
		request("POST", base, v, 400)
	}
	checkToken := func(raw string) string {
		var out struct {
			Token string `json:"token"`
		}
		if json.Unmarshal([]byte(raw), &out) != nil || len(out.Token) != 69 || store.GatewayTokenHash(out.Token) != f.p.TokenHash || strings.Contains(raw, f.p.TokenHash) {
			t.Fatal("invalid credential response")
		}
		return out.Token
	}
	first := checkToken(request("POST", base, `{"platform":"tieba","protocol":"channel.v1","account_id":"1"}`, 200))
	f.p.AdvertisedCapabilities = []string{"im.receive", "content.inspect"}
	request("PUT", item+"/grants", `{"granted_capabilities":["im.receive","content.browse"],"enabled":true}`, 200)
	list := request("GET", base, "", 200)
	if f.refreshed != "source" || !strings.Contains(list, `"online":true`) || !strings.Contains(list, `"effective_capabilities":["im.receive"]`) || strings.Contains(list, first) || strings.Contains(list, f.p.TokenHash) {
		t.Fatal("live status, grants or secret exposure")
	}
	settings := `{"dm_reply_max_chars":50,"browse_runs_per_day":24,"browse_interval_minutes":1440,"browse_items_per_run":10,"window_start_hour":23,"window_end_hour":24,"browse_options":{}}`
	for _, bad := range []string{"50", "24", "1440", "10", "23", "{}"} {
		request("PUT", item+"/settings", strings.Replace(settings, bad, "5000", 1), 400)
	}
	rename := strings.Replace(settings, `"browse_options":{}`, `"display_name":"  贴吧小号  "`, 1)
	saved := request("PUT", item+"/settings", rename, 200)
	if !strings.Contains(saved, `"display_name":"贴吧小号"`) || string(f.p.Settings.BrowseOptions) != "{}" || f.p.Settings.DMReplyMaxChars != 50 {
		t.Fatal("rename or default browse options not persisted")
	}
	request("PUT", item+"/settings", settings, 200)
	if f.p.Settings.WindowEndHour != 24 || f.p.DisplayName != "贴吧小号" {
		t.Fatal("settings not persisted")
	}
	request("POST", item+"/browse-now", "", 409)
	status = "ok"
	request("POST", item+"/browse-now", "", 200)
	request("POST", item+"/circuit/reset", `{"bucket":"browse","expected_revision":8}`, 200)
	if f.reset != "source/browse" || f.revision != 8 {
		t.Fatal("reset")
	}
	if checkToken(request("POST", item+"/token", "", 200)) == first || f.disconnected != "source/token rotated" {
		t.Fatal("rotate")
	}
	request("DELETE", item, "", 200)
	if f.p.Enabled || f.disconnected != "source/disabled" {
		t.Fatal("disable")
	}
}
func (f *gatewayFixture) ListGatewayRecentActivity(_ context.Context, id string, n int) (store.GatewayRecentActivity, error) {
	return store.GatewayRecentActivity{Inbound: []store.GatewayRecentInbound{{PeerID: id}}, Outbound: []store.GatewayRecentOutbound{}}, nil
}

type gatewayAdminSession struct {
	gateway.PlatformSession
	granted bool
	sent    gateway.OutboundRequest
	failure error
}

func (*gatewayAdminSession) SourceID() string            { return "source" }
func (*gatewayAdminSession) Protocol() string            { return "bilicat.v1" }
func (s *gatewayAdminSession) HasCapability(string) bool { return s.granted }
func (s *gatewayAdminSession) GetHealthRaw(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"unknown_writes":4}`), s.failure
}
func (s *gatewayAdminSession) GetSelfInfo(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"uid":1}`), s.failure
}
func (s *gatewayAdminSession) GetRelation(context.Context, string) (json.RawMessage, error) {
	return json.RawMessage(`{"following":true}`), s.failure
}
func (s *gatewayAdminSession) VerifyDMReplied(_ context.Context, r gateway.ReplyTarget) (json.RawMessage, error) {
	return json.Marshal(r)
}
func (s *gatewayAdminSession) GetVideoComments(_ context.Context, a, c string) (json.RawMessage, error) {
	return json.Marshal(a + c)
}
func (s *gatewayAdminSession) GetVideoDanmaku(_ context.Context, a, c string) (json.RawMessage, error) {
	return json.Marshal(a + c)
}
func (s *gatewayAdminSession) InspectVideo(_ context.Context, r gateway.VideoRef, _ time.Duration) (gateway.InspectEvidence, error) {
	return gateway.InspectEvidence{Video: gateway.VideoMetadata{Title: "title", AID: r.AID}}, nil
}
func (s *gatewayAdminSession) SendDM(ctx context.Context, r gateway.OutboundRequest) (gateway.OutboundResult, error) {
	s.sent = r
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > 15*time.Second {
		return gateway.OutboundResult{}, context.DeadlineExceeded
	}
	return gateway.OutboundResult{Outcome: "not_sent", Code: "RATE_LIMIT", Retryable: true, RetryAfterMS: 500}, errors.New("secret")
}
func (s *gatewayAdminSession) GetDelivery(_ context.Context, id, key string) (gateway.OutboundResult, error) {
	return gateway.OutboundResult{ActionID: id, Outcome: "confirmed"}, nil
}

func TestGatewayDiagnosticsHTTP(t *testing.T) {
	f := &gatewayFixture{p: store.GatewayPlatform{SourceID: "source", Platform: "bilibili", Protocol: "bilicat.v1", TokenHash: "secret", Settings: store.GatewayPlatformSettings{DMReplyMaxChars: 2}}}
	hub := gateway.NewHub(nil)
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.Default(), Options{Gateway: &GatewayAdmin{Store: f, Hub: hub, SendQQVideo: func(ctx context.Context, source, actor string, v gateway.VideoRef, note, key string) error {
		if actor != "88888" {
			return gateway.ErrVideoBinding
		}
		if source != "source" || v.AID != "42" || key == "" {
			t.Fatal(source, v, key)
		}
		return nil
	}}})
	const base = "/api/admin/gateway/platforms/registry/"
	csrf := ""
	request := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.SetBasicAuth("admin", "test-password")
		req.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		raw := w.Body.String()
		if w.Code != want || strings.Contains(raw, "secret") {
			t.Fatalf("%s got %d want %d or secret exposed", path, w.Code, want)
		}
		return raw
	}
	post := func(op, body string, status int) string {
		t.Helper()
		return request("POST", base+"test/"+op, body, status)
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	json.Unmarshal([]byte(request("GET", "/api/auth/session", "", 200)), &session)
	if raw := request("GET", base+"recent", "", 200); !strings.Contains(raw, `"peer_id":"source"`) || !strings.Contains(raw, `"outbound":[]`) {
		t.Fatal(raw)
	}
	tests := []struct{ op, body, match string }{
		{"health", "{}", `"unknown_writes":4`},
		{"inspect-video", `{"input":"av123","summarize":true}`, `"summary_fallback":true`},
		{"video-comments", `{"aid":" 1 ","cursor":"x"}`, `"result":"1x"`},
		{"video-danmaku", `{"aid":"1","cid":"2"}`, `"result":"12"`},
		{"relation", `{"peer_id":"1"}`, `"following":true`},
		{"verify-dm", `{"peer_id":"1","seq":"2","msg_key":"3"}`, `"msg_key":"3"`},
		{"delivery", `{"action_id":"id","idempotency_key":"key"}`, `"outcome":"confirmed"`},
		{"send-dm", `{"peer_id":"1","text":"你好","reply_to":{"seq":"2","msg_key":"3","occurred_at":"2026-12-16T01:02:03Z"}}`, `"retry_after_ms":500`},
	}
	for _, tc := range tests {
		post(tc.op, tc.body, 403)
	}
	csrf = session.Token
	for _, tc := range tests {
		post(tc.op, tc.body, 409)
	}
	s := &gatewayAdminSession{}
	if hub.Reserve(s) != nil || !hub.Activate(s) {
		t.Fatal("activate")
	}
	for _, tc := range tests[1:] {
		post(tc.op, tc.body, 409)
		post(tc.op, "{}", 400)
	}
	s.granted = true
	for _, tc := range tests {
		raw := post(tc.op, tc.body, 200)
		if !strings.Contains(raw, tc.match) || !strings.Contains(raw, "duration_ms") {
			t.Fatal(tc.op, raw)
		}
	}
	r := s.sent
	if id, err := uuid.Parse(r.ActionID); err != nil || id.Version() != 4 || r.IdempotencyKey != "admin_test:"+r.ActionID || !r.AllowReplied || r.ReplyTo.PeerID != "1" || r.ReplyTo.Seq != "2" || time.Until(r.ExpiresAt) < 9*time.Minute {
		t.Fatal(r)
	}
	for op, bodies := range map[string][]string{
		"inspect-video":  {`{"input":"bad"}`, `{"aid":"1","url":"https://example.org"}`, `{"input":"av1","page":-1}`},
		"video-comments": {`{"aid":"1x"}`}, "video-danmaku": {`{"aid":"1","cid":" "}`},
		"verify-dm": {`{"peer_id":"1","seq":"2","msg_key":"3","occurred_at":"bad"}`},
		"delivery":  {`{"action_id":"id"}`},
		"send-dm":   {`{"peer_id":"1","text":"x"}`, strings.Replace(tests[7].body, "你好", "你好呀", 1), strings.Replace(tests[7].body, "2026", "bad", 1)},
	} {
		for _, body := range bodies {
			post(op, body, 400)
		}
	}
	for _, input := range []string{"BV1xx411c7mD", "https://www.bilibili.com/video/BV1xx411c7mD?p=2"} {
		if !strings.Contains(post("inspect-video", `{"input":"`+input+`"}`, 200), `"bvid":"BV1xx411c7mD"`) {
			t.Fatal(input)
		}
	}
	s.failure = context.DeadlineExceeded
	post("relation", tests[4].body, 504)
	s.failure = errors.New("secret")
	post("health", "{}", 502)
	post("send-video", `{"channel":"client","video":{"aid":"42"},"peer_id":"1","reply_to":{"seq":"2","msg_key":"3","occurred_at":"2026-12-16T01:02:03Z"}}`, 200)
	if !s.sent.AllowReplied || s.sent.MediaRef == nil || s.sent.MediaRef.AID != "42" {
		t.Fatal(s.sent)
	}
	post("send-video", `{"channel":"client","video":{"aid":"42"},"peer_id":"1"}`, 400)
	queued := post("send-video", `{"channel":"qq","video":{"aid":"42"},"qq_actor_id":"88888"}`, 200)
	if !strings.Contains(queued, `"format":"mini_app_ark"`) || !strings.Contains(queued, `"fallback":"text"`) {
		t.Fatal(queued)
	}
	post("send-video", `{"channel":"qq","video":{"aid":"42"},"qq_actor_id":"77777"}`, 400)
	s.failure = gateway.ErrUnsupported
	post("health", "{}", 200)
	f.p.Protocol = "channel.v1"
	f.p.Platform = "tieba"
	post("inspect-video", `{"input":"http://example.org/post"}`, 200)
	post("send-dm", `{"peer_id":"1","text":"x"}`, 200)
}
