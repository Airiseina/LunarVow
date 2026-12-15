package external

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientDigestContractCapabilityAndDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/prefix/api/plugins/v1/digest" || r.Header.Get("Authorization") != "Bearer test-scoped" || r.URL.Query().Get("tenant") != "a" {
			t.Error(r.Method, r.URL)
		}
		var req DigestRequest
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil || req.System != "custom" || req.User != "public" || req.MaxTokens != 512 || !req.JSONObject || req.Operation != "example" {
			t.Error(req, e)
		}
		_ = json.NewEncoder(w).Encode(DigestResponse{Text: `{"ok":true}`})
	}))
	defer srv.Close()
	client := New(srv.URL+"/prefix?tenant=a", "demo", "test-scoped", WithHTTPClient(&http.Client{Transport: deadlineTransport{t: t, base: http.DefaultTransport}}))
	client.remember(Sync{GrantedCapabilities: []string{CapLLMDigest}})
	if !client.HasCapability("llm_digest") {
		t.Fatal("missing capability")
	}
	out, e := client.Digest(t.Context(), DigestRequest{System: "custom", User: "public", MaxTokens: 512, JSONObject: true, Operation: "example"})
	if e != nil || !strings.Contains(out.Text, "true") {
		t.Fatal(out, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = client.Digest(ctx, DigestRequest{User: "x"}); e == nil {
		t.Fatal("ignored cancellation")
	}
}

type deadlineTransport struct {
	t    *testing.T
	base http.RoundTripper
}

func (d deadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Context().Err() == nil {
		until, ok := r.Context().Deadline()
		if !ok || time.Until(until) < 180*time.Second {
			d.t.Error("digest deadline too short")
		}
	}
	return d.base.RoundTrip(r)
}

func TestHTTPActionOutlivesServerWriteTimeout(t *testing.T) {
	runner := &Runner{Manifest: Manifest{PluginID: "demo", Actions: []Action{{ID: "run_now"}}}, StateFile: t.TempDir() + "/state.json", HandleCommand: func(ctx context.Context, c Command) (string, error) {
		time.Sleep(80 * time.Millisecond)
		return "done", ctx.Err()
	}}
	server := httptest.NewUnstartedServer(runner.Handler())
	server.Config.WriteTimeout = 10 * time.Millisecond
	server.Start()
	defer server.Close()
	res, e := server.Client().Post(server.URL+"/actions/run_now", "application/json", strings.NewReader(`{"command_id":1,"payload":{}}`))
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
}
