package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/store"
)

func TestChatTriggerValidation(t *testing.T) {
	valid := store.PluginChatTrigger{ID: "identify", Aliases: []string{"#这是什么鸡"}, AllowDM: true}
	m := store.ExternalManifest{PluginID: "demo", Name: "demo", Version: "1", ChatTriggers: []store.PluginChatTrigger{valid}}
	if err := ValidateExternalManifest(m); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []store.PluginChatTrigger{
		{ID: "../bad", Aliases: []string{"x"}}, {ID: "identify"}, {ID: "identify", Aliases: []string{" "}},
		{ID: "identify", Aliases: []string{" x"}}, {ID: "identify", Aliases: []string{"x\ny"}}, {ID: "identify", Aliases: []string{strings.Repeat("鸡", 81)}},
		{ID: "identify", Aliases: []string{"x"}, Description: "x\x00"},
	} {
		m.ChatTriggers = []store.PluginChatTrigger{bad}
		if ValidateExternalManifest(m) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	m.ChatTriggers = []store.PluginChatTrigger{valid, valid}
	if ValidateExternalManifest(m) == nil {
		t.Fatal("duplicate IDs")
	}
	m.ChatTriggers = make([]store.PluginChatTrigger, 33)
	if ValidateExternalManifest(m) == nil {
		t.Fatal("too many triggers")
	}
}

type chatTransport func(*http.Request) (*http.Response, error)

func (f chatTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCallChatToolAuthorizationAndHTTP(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/prefix/chat-tools/identify" || r.URL.Query().Get("v") != "1" || r.Header.Get("Authorization") != "Bearer service-token" {
			t.Error("bad request", r.URL)
		}
		var in ChatToolRequest
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.TriggerID != "identify" || in.Text != "args" {
			t.Error("bad payload")
		}
		_, _ = w.Write([]byte(`{"reply_text":"结果","quote_origin":true}`))
	}))
	defer server.Close()
	repo := &pullRepo{p: store.ExternalPlugin{Enabled: true, GrantedCapabilities: []string{"chat_tool"}, ExternalManifest: store.ExternalManifest{PluginID: "demo", Mode: "http", EndpointURL: server.URL + "/prefix?v=1", ChatTriggers: []store.PluginChatTrigger{{ID: "identify"}}}, EndpointToken: "service-token"}}
	s := ExternalService{Open: func(context.Context) (ExternalRepository, error) { return repo, nil }}
	for _, tc := range []struct {
		mode           string
		enabled, grant bool
		trigger        string
	}{{"pull", true, true, "identify"}, {"http", false, true, "identify"}, {"http", true, false, "identify"}, {"http", true, true, "unknown"}} {
		repo.p.Mode, repo.p.Enabled = tc.mode, tc.enabled
		repo.p.GrantedCapabilities = nil
		if tc.grant {
			repo.p.GrantedCapabilities = []string{"chat_tool"}
		}
		if _, err := s.CallChatTool(t.Context(), "demo", tc.trigger, ChatToolRequest{}); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
	if requests != 0 {
		t.Fatal("HTTP before authorization")
	}
	repo.p.Mode, repo.p.Enabled, repo.p.GrantedCapabilities = "http", true, []string{"chat_tool"}
	out, err := s.CallChatTool(t.Context(), "demo", "identify", ChatToolRequest{Text: "args"})
	if err != nil || out.ReplyText != "结果" || !out.QuoteOrigin {
		t.Fatal(out, err)
	}
	// A shared client's short Timeout must not cut the 180-second context short.
	shared := &http.Client{Timeout: time.Millisecond, Transport: chatTransport(func(q *http.Request) (*http.Response, error) {
		d, ok := q.Context().Deadline()
		if !ok || time.Until(d) < 179*time.Second || time.Until(d) > 180*time.Second {
			t.Error("wrong deadline")
		}
		time.Sleep(5 * time.Millisecond)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"reply_text":"ok"}`)), Header: make(http.Header)}, nil
	})}
	s.HTTPClient = shared
	if _, err = s.CallChatTool(t.Context(), "demo", "identify", ChatToolRequest{}); err != nil {
		t.Fatal(err)
	}
	if shared.Timeout != time.Millisecond {
		t.Fatal("shared client mutated")
	}
	s.HTTPClient = &http.Client{Transport: chatTransport(func(q *http.Request) (*http.Response, error) { <-q.Context().Done(); return nil, q.Context().Err() })}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer cancel()
	if _, err = s.CallChatTool(ctx, "demo", "identify", ChatToolRequest{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("deadline not propagated", err)
	}
}
