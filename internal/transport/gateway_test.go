package transport

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/store"
)

type gatewayFixture struct {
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
