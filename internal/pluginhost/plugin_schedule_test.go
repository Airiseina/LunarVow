package pluginhost

import (
	"context"
	"encoding/json"
	"lunarvow/internal/store"
	"net/http"
	"net/http/httptest"
	"testing"
)

type actionScheduleFake struct {
	PlatformRepository
	p        store.ExternalPlugin
	action   string
	payload  json.RawMessage
	finished bool
}

func (f *actionScheduleFake) Plugin(context.Context, string) (store.ExternalPlugin, error) {
	return f.p, nil
}
func (f *actionScheduleFake) QueuePluginCommand(_ context.Context, id, action string, payload json.RawMessage) (int64, error) {
	f.action = action
	f.payload = payload
	return 42, nil
}
func (f *actionScheduleFake) FinishPluginCommand(context.Context, string, int64, string, string) error {
	f.finished = true
	return nil
}
func (f *actionScheduleFake) HeartbeatPlugin(context.Context, string, string, string, *[]string) error {
	return nil
}

func TestScheduledActionSupportsHTTPAndPullAndMergesPayload(t *testing.T) {
	for _, mode := range []string{"http", "pull"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/actions/run_now" {
					t.Error(r.URL.Path)
				}
				w.Write([]byte(`{"state":"completed","result":"done"}`))
			}))
			defer srv.Close()
			f := &actionScheduleFake{p: store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: "demo", Mode: mode, EndpointURL: srv.URL, Actions: []store.PluginAction{{ID: "run_now"}}}, Enabled: true}}
			svc := &ExternalService{Open: func(context.Context) (ExternalRepository, error) { return f, nil }}
			id, e := svc.TriggerScheduledAction(t.Context(), "demo", "2026-12-15 08:30", store.PluginScheduleOptions{Payload: json.RawMessage(`{"custom":42,"trigger_kind":"manual","slot":"old"}`)})
			if e != nil || id != 42 || f.action != "run_now" {
				t.Fatal(id, e, f.action)
			}
			var payload map[string]any
			if json.Unmarshal(f.payload, &payload) != nil || payload["trigger_kind"] != "scheduled" || payload["slot"] != "2026-12-15 08:30" || payload["custom"] != float64(42) {
				t.Fatal(string(f.payload))
			}
			if (mode == "http") != (calls == 1 && f.finished) {
				t.Fatal(mode, calls, f.finished)
			}
			if _, e = svc.TriggerScheduledAction(t.Context(), "demo", "slot", store.PluginScheduleOptions{Payload: json.RawMessage(`[]`)}); e == nil {
				t.Fatal("accepted non-object payload")
			}
		})
	}
}
