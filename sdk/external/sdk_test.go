package external

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProtocolFixtures(t *testing.T) {
	for name, v := range map[string]any{"manifest": &Manifest{}, "sync": &Sync{}, "heartbeat": &Heartbeat{}, "life-feed": &LifeFeed{}, "feed-result": &FeedResult{}, "digest-request": &DigestRequest{}, "digest-response": &DigestResponse{}} {
		raw, e := os.ReadFile("testdata/protocol/" + name + ".json")
		if e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(raw, v); e != nil {
			t.Fatal(e)
		}
		encoded, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		var a, b any
		_ = json.Unmarshal(raw, &a)
		_ = json.Unmarshal(encoded, &b)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%s: %s", name, encoded)
		}
	}
	b := Schema(String("name").Title("名称").Default("").Order(1).Group("基础"))
	if *b["name"].Order != 1 {
		t.Fatal(b)
	}
}
func TestClientErrorsCapabilitiesAndPrefix(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" || r.URL.Query().Get("v") != "2" {
			t.Error("auth/query")
		}
		switch r.URL.Path {
		case "/prefix/api/plugins/v1/register", "/prefix/api/plugins/v1/heartbeat":
			_ = json.NewEncoder(w).Encode(Sync{GrantedCapabilities: []string{CapPushForward}})
		case "/prefix/api/plugins/v1/life-feed":
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"未授权"}`))
		case "/prefix/api/plugins/v1/runs":
			_, _ = w.Write([]byte(`{"runs":[{"id":1,"state":"completed"}]}`))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	c := New(server.URL+"/prefix?v=2", "fixture", "fixture-token")
	if _, e := c.Register(t.Context(), Manifest{}); e != nil {
		t.Fatal(e)
	}
	if !c.HasCapability(CapPushForward) || c.HasCapability(CapLifeFeed) {
		t.Fatal("grant cache")
	}
	_, e := c.ReportLifeFeed(t.Context(), LifeFeed{})
	var api *APIError
	if !errors.As(e, &api) || api.StatusCode != 403 || api.Message != "未授权" {
		t.Fatal(e)
	}
	runs, e := c.Runs(t.Context())
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
}
func TestRingLogConcurrentMaskingAndShortValues(t *testing.T) {
	var output bytes.Buffer
	h := NewRingLogHandler(slog.NewTextHandler(&output, nil))
	h.RegisterSecret("fixture-token")
	h.RegisterSecret("a")
	logger := slog.New(h).With("key", "fixture-token")
	var wg sync.WaitGroup
	for i := 0; i < 25; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); logger.Info("a Bearer abcdef fixture-token " + strings.Repeat("星", 320)) }()
	}
	wg.Wait()
	lines := h.Snapshot()
	if len(lines) != 15 {
		t.Fatal(len(lines))
	}
	for _, s := range lines {
		if len([]rune(s)) > 300 || strings.Contains(s, "fixture-token") || strings.Contains(s, "abcdef") || !strings.Contains(s, "a Bearer ***") {
			t.Fatal(s)
		}
	}
	if strings.Contains(output.String(), "fixture-token") {
		t.Fatal("downstream leaked")
	}
	logger.Debug("skip")
	if len(h.Snapshot()) != 15 {
		t.Fatal("debug retained")
	}
}
func TestPullRunnerRestartDedupeConfigLogsAndCancellation(t *testing.T) {
	var effects, heartbeats, configs atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugins/v1/register":
			_ = json.NewEncoder(w).Encode(Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"key": "secret-config"}, GrantedCapabilities: []string{CapLifeFeed}})
		case "/api/plugins/v1/heartbeat":
			var h Heartbeat
			_ = json.NewDecoder(r.Body).Decode(&h)
			if h.RecentLogs == nil {
				t.Error("missing logs")
			}
			heartbeats.Add(1)
			_ = json.NewEncoder(w).Encode(Sync{Enabled: true, ConfigVersion: 2, ConfigValues: map[string]any{"key": "secret-config"}, PendingCommands: []Command{{ID: 9, ActionID: "refresh"}}})
		case "/api/plugins/v1/commands/9/finish":
			_, _ = w.Write([]byte(`{"saved":true}`))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	state := filepath.Join(t.TempDir(), "state.json")
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 65*time.Millisecond)
		h := NewRingLogHandler(nil)
		runner := Runner{Client: New(server.URL, "fixture", "fixture-token"), Log: h, StateFile: state, HeartbeatInterval: time.Millisecond, Manifest: Manifest{ConfigSchema: map[string]Field{"key": {Type: "secret"}}}, OnConfigChange: func(s Sync) { configs.Add(1); slog.New(h).Info("secret-config") }, HandleCommand: func(context.Context, Command) (string, error) { effects.Add(1); return "done", nil }}
		if e := runner.Run(ctx); e != nil {
			t.Fatal(e)
		}
		cancel()
		if strings.Contains(strings.Join(h.Snapshot(), " "), "secret-config") {
			t.Fatal("config secret leak")
		}
	}
	if effects.Load() != 1 || heartbeats.Load() < 2 || configs.Load() != 4 {
		t.Fatal(effects.Load(), heartbeats.Load(), configs.Load())
	}
	for i := 0; i < 10; i++ {
		if d := backoff(i); d < 750*time.Millisecond || d > 60*time.Second {
			t.Fatal(d)
		}
	}
}
func TestHTTPRunnerPrefixAuthDedupeAndDisabled(t *testing.T) {
	count := 0
	r := Runner{Manifest: Manifest{Actions: []Action{{ID: "refresh"}}}, BearerToken: "outbound-token", StateFile: filepath.Join(t.TempDir(), "state.json"), HandleCommand: func(context.Context, Command) (string, error) { count++; return "done", nil }}
	h := http.StripPrefix("/plugin", r.Handler())
	call := func(method, path, body, token string) int {
		q := httptest.NewRequest(method, "/plugin"+path, strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code
	}
	if call("GET", "/manifest", "", "wrong") != 401 {
		t.Fatal("auth bypass")
	}
	if call("GET", "/manifest", "", "outbound-token") != 200 {
		t.Fatal("manifest")
	}
	for range 2 {
		if call("POST", "/actions/refresh", `{"command_id":1}`, "outbound-token") != 200 {
			t.Fatal("action")
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	if call("PUT", "/config", `{"enabled":false,"config_version":2}`, "outbound-token") != 200 || call("POST", "/actions/refresh", `{"command_id":2}`, "outbound-token") != 409 {
		t.Fatal("disabled")
	}
}

func TestRunnerBacksOffAndRetriesRegistration(t *testing.T) {
	var registrations atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if registrations.Add(1) == 1 {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"error":"temporary"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(Sync{Enabled: false, ConfigVersion: 1})
	}))
	defer remote.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	start := time.Now()
	runner := Runner{Client: New(remote.URL, "fixture", "fixture-token"), StateFile: filepath.Join(t.TempDir(), "state.json"), OnConfigChange: func(Sync) { cancel() }}
	if err := runner.Run(ctx); err != nil || registrations.Load() != 2 || time.Since(start) < 750*time.Millisecond {
		t.Fatal(registrations.Load(), err)
	}
}
