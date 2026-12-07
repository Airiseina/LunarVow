package external

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOnSyncRunsWithoutConfigChanges(t *testing.T) {
	var syncs atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Sync{Enabled: true, ConfigVersion: 1})
	}))
	defer s.Close()
	r := Runner{Client: New(s.URL, "fixture", "fixture-token"), StateFile: filepath.Join(t.TempDir(), "state.json"), HeartbeatInterval: time.Millisecond,
		OnSync: func(context.Context, Sync) {
			if syncs.Add(1) == 3 {
				cancel()
			}
		}}
	if err := r.Run(ctx); err != nil || syncs.Load() != 3 {
		t.Fatal(err, syncs.Load())
	}
}

func TestHTTPCommandDoesNotBecomePullReceipt(t *testing.T) {
	var calls, receipts int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { receipts++; w.Write([]byte(`{}`)) }))
	defer s.Close()
	r := Runner{Client: New(s.URL, "fixture", "fixture-token"), StateFile: filepath.Join(t.TempDir(), "state.json"), Manifest: Manifest{Actions: []Action{{ID: "run_now"}}},
		HandleCommand: func(context.Context, Command) (string, error) { calls++; return "accepted", nil }}
	for range 2 {
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/actions/run_now", strings.NewReader(`{"command_id":1}`)))
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	if err := r.flushReceipts(t.Context()); err != nil || receipts != 0 || calls != 1 {
		t.Fatal(err, receipts, calls)
	}
	state, err := loadState(r.StateFile)
	if err != nil || state["1"].Origin != "http" || !state["1"].Acknowledged {
		t.Fatal(state, err)
	}
}

func TestCrashMarkerPreventsReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := saveState(path, map[string]commandResult{"9": {State: "failed", Result: "interrupted"}}); err != nil {
		t.Fatal(err)
	}
	r := Runner{StateFile: path, HandleCommand: func(context.Context, Command) (string, error) { t.Fatal("replayed"); return "", nil }}
	v, err := r.execute(t.Context(), Command{ID: 9})
	if err != nil || v.State != "failed" {
		t.Fatal(v, err)
	}
}

func TestDisabledHeartbeatRetriesCompletedReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var heartbeats, finishes, executions atomic.Int32
	var disabled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/plugins/v1/register":
			_ = json.NewEncoder(w).Encode(Sync{Enabled: true, ConfigVersion: 1})
		case "/api/plugins/v1/heartbeat":
			n := heartbeats.Add(1)
			_ = json.NewEncoder(w).Encode(Sync{Enabled: n == 1, ConfigVersion: int64(n), PendingCommands: []Command{{ID: int64(n), ActionID: "run_now"}}})
		case "/api/plugins/v1/commands/1/finish":
			var receipt struct{ State, Result string }
			if err := json.NewDecoder(req.Body).Decode(&receipt); err != nil || receipt.State != "completed" || receipt.Result != "done" {
				t.Error("invalid completed receipt", err)
			}
			if finishes.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"temporary"}`))
				return
			}
			if !disabled.Load() {
				t.Error("receipt retried before receiving the disabled heartbeat")
			}
			_, _ = w.Write([]byte(`{"saved":true}`))
		default:
			t.Error("unexpected request", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	r := Runner{Client: New(server.URL, "fixture", "fixture-token"), StateFile: filepath.Join(t.TempDir(), "commands.json"), HeartbeatInterval: time.Millisecond,
		HandleCommand: func(context.Context, Command) (string, error) { executions.Add(1); return "done", nil },
		OnSync: func(_ context.Context, v Sync) {
			if !v.Enabled {
				disabled.Store(true)
			}
			if heartbeats.Load() >= 3 {
				cancel()
			}
		}}
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := loadState(r.StateFile)
	if err != nil || !state["1"].Acknowledged || finishes.Load() != 2 || executions.Load() != 1 || !disabled.Load() {
		t.Fatal("receipt not acknowledged while disabled", state, err, finishes.Load(), executions.Load())
	}
}
