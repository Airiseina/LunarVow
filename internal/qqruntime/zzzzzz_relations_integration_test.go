//go:build integration

package qqruntime_test

import (
	"context"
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
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
)

func TestA6RelationScoreManagement(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("use disposable integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	password := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err = store.Migrate(ctx, db, password, "up", log); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const account, friend, group, admin = "20701", "20702", "20703", "20704"
	ledger, err := store.OpenQQ(ctx, pool, account)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.OpenQQ(ctx, pool, "20705")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id,score,proactive_optout,media_optout)
      VALUES($1,$3,0,true,true),($2,$3,17,false,false)`, ledger.SourceID, other.SourceID, friend); err != nil {
		t.Fatal(err)
	}

	scores := &store.Relations{Pool: pool, Account: account, QQAdminID: admin}
	handler := transport.NewHTTP(app.StatusService{}, "operator", "panel-test-password", log, transport.Options{Relations: scores})
	request := func(method, path string, form url.Values, loggedIn bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if loggedIn {
			req.SetBasicAuth("operator", "panel-test-password")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	if w := request(http.MethodGet, "/relations", nil, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated panel returned %d", w.Code)
	}
	w := request(http.MethodGet, "/relations", nil, true)
	fields := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || len(fields) != 2 || !strings.Contains(w.Body.String(), "好感度管理") {
		t.Fatalf("score editor did not render: %d", w.Code)
	}
	save := func(kind, id, value, token string, loggedIn bool) *httptest.ResponseRecorder {
		t.Helper()
		return request(http.MethodPost, "/relations", url.Values{"kind": {kind}, "id": {id}, "score": {value}, "csrf": {token}}, loggedIn)
	}
	if w = save("friend", friend, "-10", fields[1], false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated write returned %d", w.Code)
	}
	if w = save("friend", friend, "-10", "invalid", true); w.Code != http.StatusForbidden {
		t.Fatalf("write without valid CSRF returned %d", w.Code)
	}
	for _, input := range [][3]string{{"friend", friend, "-101"}, {"group", group, "101"}, {"group", group, "-101"},
		{"friend", "0" + friend, "0"}, {"friend", account, "60"}} {
		if w = save(input[0], input[1], input[2], fields[1], true); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid target or score returned %d", w.Code)
		}
	}
	checkSaved := func(kind, id, value, state string) {
		t.Helper()
		w := save(kind, id, value, fields[1], true)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("save returned %d: %s", w.Code, w.Body.String())
		}
		location := strings.SplitN(w.Header().Get("Location"), "#", 2)[0]
		w = request(http.MethodGet, location, nil, true)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "好感分已保存") ||
			!strings.Contains(body, `name="score" value="`+value+`"`) || !strings.Contains(body, state) {
			t.Fatalf("saved value or state missing on page: %d", w.Code)
		}
	}

	checkSaved("friend", admin, "60", "好友与联系人")
	checkSaved("friend", friend, "-10", "好友与联系人")
	if allowed, err := ledger.PrivateReplyAllowed(ctx, "dm", friend, admin); err != nil || allowed {
		t.Fatalf("negative score did not affect the DM gate: %v, %v", allowed, err)
	}
	checkSaved("friend", friend, "60", "好友与联系人")
	if allowed, err := ledger.PrivateReplyAllowed(ctx, "dm", friend, admin); err != nil || !allowed {
		t.Fatalf("restored score did not affect the DM gate: %v, %v", allowed, err)
	}
	var correct bool
	err = pool.QueryRow(ctx, `SELECT r.score=60 AND r.proactive_optout AND r.media_optout AND other.score=17
      FROM qq_relations r JOIN qq_relations other ON other.actor_id=r.actor_id
      WHERE r.source_id=$1 AND other.source_id=$2 AND r.actor_id=$3`, ledger.SourceID, other.SourceID, friend).Scan(&correct)
	if err != nil || !correct {
		t.Fatalf("score update affected preferences or another account: %v", err)
	}
	checkSaved("friend", "20706", "59", "好友与联系人")
	checkSaved("group", group, "84", "活跃")
	key := "qq:" + account + ":group:" + group
	if _, err = pool.Exec(ctx, `UPDATE qq_group_activity SET scored_at=now()-interval '2 days',muted_until=now()+interval '1 hour'
      WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, key); err != nil {
		t.Fatal(err)
	}
	w = request(http.MethodGet, "/relations?kind=group&id="+group, nil, true)
	if !strings.Contains(w.Body.String(), `name="score" value="84"`) {
		t.Fatal("group editor did not display the saved score across idle days")
	}
	checkSaved("group", group, "65", "熟悉 · 静默中")
	checkSaved("group", group, "0", "新群 · 静默中")
	var count int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor_id='admin:operator' AND operation='set_score'
	AND object_key IN ($1,$2,$3)`, ledger.SourceID+":"+friend, ledger.SourceID+":"+group, ledger.SourceID+":20706").Scan(&count)
	if err != nil || count != 6 {
		t.Fatalf("score changes not recorded with operator and scope: %d, %v", count, err)
	}
}
