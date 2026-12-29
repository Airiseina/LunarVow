package diagnostics

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"lunarvow/internal/app"
)

func Model(client *http.Client, mode, url, token, id string) app.Probe {
	if mode != "openai_compatible" {
		return fixed(mode)
	}
	return func(ctx context.Context) app.Check {
		var result struct {
			Data []struct{ ID string }
		}
		if code := fetch(ctx, client, url, token, &result); code != "" {
			return unavailable(code)
		}
		if result.Data == nil {
			return unavailable("invalid_model_list")
		}
		for _, item := range result.Data {
			if item.ID == id {
				return app.Check{State: "listed"}
			}
		}
		return unavailable("model_not_listed")
	}
}

func TestQQStatus(t *testing.T) {
	cases := []struct {
		body   string
		status int
		want   app.Check
	}{
		{`{"status":"ok","retcode":0,"data":{"online":false,"good":false}}`, 200, app.Check{State: "offline", Code: "onebot_reports_offline"}},
		{`{"status":"ok","retcode":0,"data":{"online":true,"good":true}}`, 200, app.Check{State: "online"}},
		{`{"status":"ok","retcode":0,"data":{}}`, 200, app.Check{State: "unavailable", Code: "invalid_onebot_status"}},
		{`upstream credentials and response text`, 401, app.Check{State: "unavailable", Code: "authentication_failed"}},
	}
	client := NewClient()
	defer client.CloseIdleConnections()
	for _, tc := range cases {
		t.Run(tc.want.State+"/"+tc.want.Code, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/get_status" || r.Header.Get("Authorization") != "Bearer test-token" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			got := QQ(client, s.URL+"/get_status", "test-token")(context.Background())
			if got != tc.want {
				t.Fatalf("status = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestModelProbeDoesNotFollowRedirect(t *testing.T) {
	redirected := make(chan struct{}, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected <- struct{}{}
	}))
	defer target.Close()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"a1-model"}]}`)
	}))
	defer provider.Close()
	client := NewClient()
	defer client.CloseIdleConnections()
	ctx := context.Background()
	if got := Model(client, "openai_compatible", provider.URL+"/models", "test-key", "a1-model")(ctx); got.State != "listed" {
		t.Fatalf("model list result = %+v", got)
	}
	if got := Model(client, "openai_compatible", provider.URL+"/redirect", "test-key", "a1-model")(ctx); got.State != "unavailable" {
		t.Fatalf("redirect result = %+v", got)
	}
	select {
	case <-redirected:
		t.Fatal("probe followed an untrusted redirect")
	default:
	}
}
