//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/config"
	"lunarvow/internal/model"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
	"lunarvow/sdk"
)

type pluginModel struct{}

func (pluginModel) Generate(_ context.Context, _ model.Target, messages []model.Message, _ int) (model.Result, error) {
	if len(messages) != 1 || messages[0].Role != "user" || messages[0].Text != "Reply with OK." {
		return model.Result{}, model.Failure{Code: "unexpected_input"}
	}
	return model.Result{Text: "OK"}, nil
}

func TestA7BuiltinPluginAdministration(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("use disposable integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	password := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	if err = store.Migrate(ctx, db, password, "up", log); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	state := store.Plugins{Pool: pool}
	catalog := store.Models{Pool: pool}
	if err = catalog.Activate(ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
	gateway := model.New(catalog, pluginModel{}, model.Uniform(model.Target{Provider: "test", Model: "chat"}), map[string]bool{"test": true})
	newHandler := func() http.Handler {
		t.Helper()
		plugins, err := pluginhost.New(state, gateway)
		if err != nil {
			t.Fatal(err)
		}
		return transport.NewHTTP(app.StatusService{}, "operator", "test-password", log, transport.Options{Plugins: plugins})
	}
	handler := newHandler()
	request := func(method string, form url.Values, authorized bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/plugins", strings.NewReader(form.Encode())).WithContext(ctx)
		if authorized {
			req.SetBasicAuth("operator", "test-password")
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	formToken := regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	read := func(statusText string) string {
		t.Helper()
		res := request(http.MethodGet, nil, true)
		token := formToken.FindStringSubmatch(res.Body.String())
		if res.Code != http.StatusOK || len(token) != 2 || !strings.Contains(res.Body.String(), statusText) {
			t.Fatalf("plugin console did not show %q (HTTP %d)", statusText, res.Code)
		}
		return token[1]
	}
	csrf := read("已停用")
	post := func(op, id string, want int) string {
		t.Helper()
		res := request(http.MethodPost, url.Values{"operation": {op}, "id": {id}, "csrf": {csrf}}, true)
		if res.Code != want {
			t.Fatalf("plugin operation %s returned HTTP %d, expected %d", op, res.Code, want)
		}
		return res.Body.String()
	}
	if res := request(http.MethodGet, nil, false); res.Code != http.StatusUnauthorized {
		t.Fatalf("plugin console was public: HTTP %d", res.Code)
	}
	form := url.Values{"operation": {"enable"}, "id": {"example"}}
	if res := request(http.MethodPost, form, true); res.Code != http.StatusForbidden {
		t.Fatalf("a cross-site form could enable the plugin: HTTP %d", res.Code)
	}
	post("enable", "unknown", http.StatusNotFound)
	post("check", "example", http.StatusConflict)
	post("enable", "example", http.StatusSeeOther)
	key := store.PluginKey{ID: "example", Version: "0.1.0"}
	first, err := state.Installation(ctx, key)
	if err != nil || !first.Enabled {
		t.Fatalf("installation was not enabled: %v", err)
	}
	if body := post("check", "example", http.StatusOK); !strings.Contains(body, "累计自检成功 1 次") {
		t.Fatal("a successful check did not report the stored count")
	}
	handler = newHandler()
	csrf = read("已启用")
	post("disable", "example", http.StatusSeeOther)
	post("check", "example", http.StatusConflict)
	post("enable", "example", http.StatusSeeOther)
	var failure sdk.Error
	if _, err := state.CompareAndSwapPluginState(ctx, first, "admin:smoke", "runs", 1, json.RawMessage(`999`)); !errors.As(err, &failure) || failure.Code != "not_enabled" {
		t.Fatalf("an invocation from before disable was allowed to write: %v", err)
	}
	if body := post("check", "example", http.StatusOK); !strings.Contains(body, "累计自检成功 2 次") {
		t.Fatal("plugin state did not survive a rebuild of the host and a disable/enable cycle")
	}
	var calls, changes int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM model_calls WHERE purpose='plugin' AND role='chat' AND state='ok'),
      (SELECT count(*) FROM audit_log WHERE object_kind='plugin' AND object_key='example@0.1.0' AND actor_id='admin:operator')`).Scan(&calls, &changes); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || changes != 3 {
		t.Fatalf("unexpected audit records: model=%d controls=%d", calls, changes)
	}
}
