//go:build integration

package qqruntime_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"lunarvow/internal/app"
	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
	"lunarvow/migrations"
)

func TestPersonaMigration26To27RoundTrip(t *testing.T) {
	f := phaseOneDB(t, "29901")
	name := "persona_upgrade_" + strings.ToLower(rand.Text())
	schema := pgx.Identifier{name}.Sanitize()
	f.sql("CREATE SCHEMA " + schema)
	defer f.sql("DROP SCHEMA " + schema + " CASCADE")
	cfg := f.pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithTableName(name+".goose_db_version"))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		up      bool
		version int64
	}{{true, migrations.Version}, {false, 0}, {true, migrations.Version}} {
		if step.up {
			_, err = provider.UpTo(f.ctx, step.version)
		} else {
			_, err = provider.DownTo(f.ctx, step.version)
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	var core, version string
	raw, err := os.ReadFile("../prompt/testdata/sena-v3.json")
	if err != nil {
		t.Fatal(err)
	}
	var historical map[string]string
	if err = json.Unmarshal(raw, &historical); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(f.ctx, `SELECT core_prompt,version FROM personas WHERE id='sena' AND is_active`).Scan(&core, &version); err != nil || strings.ReplaceAll(core, "\r\n", "\n") != historical["Core"] || version != prompt.DefaultVersion {
		t.Fatal("seed differs", version, err)
	}
}

type personaCapture func(context.Context, model.Target, []model.Message, int) (model.Result, error)

func (f personaCapture) Generate(c context.Context, t model.Target, m []model.Message, n int) (model.Result, error) {
	return f(c, t, m, n)
}

func TestPersonasAdminCRUDHotPublicationAndEpochIsolation(t *testing.T) {
	f := phaseOneDB(t, "29911")
	s := &store.Personas{Pool: f.pool}
	original, err := s.Active(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.Activate(context.Background(), original.ID, "cleanup")
		_ = s.Delete(context.Background(), "persona-test", "cleanup")
	})
	f.set("friend", "29912", 80)
	f.receive(1, "29912", "", "你好", false, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	_, err = f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	h := transport.NewHTTP(app.StatusService{}, "admin", "fixture-password", slog.New(slog.NewTextHandler(io.Discard, nil)), transport.Options{Personas: s})
	token := ""
	request := func(method, path string, value any, auth bool) *httptest.ResponseRecorder {
		var body io.Reader
		if value != nil {
			raw, _ := json.Marshal(value)
			body = strings.NewReader(string(raw))
		}
		r := httptest.NewRequest(method, path, body)
		if auth {
			r.SetBasicAuth("admin", "fixture-password")
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "/api/admin/personas", nil, false); w.Code != 401 {
		t.Fatal("unauthenticated access", w.Code)
	}
	if w := request("POST", "/api/admin/personas", map[string]string{}, true); w.Code != 403 {
		t.Fatal("CSRF bypass", w.Code)
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	w := request("GET", "/api/auth/session", nil, true)
	_ = json.Unmarshal(w.Body.Bytes(), &session)
	token = session.Token
	p := store.Persona{Persona: prompt.DefaultPersona()}
	p.ID = "persona-test"
	p.Name = "测试角色"
	p.Version = ""
	p.Core = "测试人设：自然聊天"
	p.IsActive = true
	w = request("POST", "/api/admin/personas", p, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	active, err := s.Active(f.ctx)
	if err != nil || active.ID != p.ID || active.Version == "" {
		t.Fatal(active, err)
	}
	if !f.s.MemoryCurrent(f.ctx, turn.Thread, turn.Message.Actor, turn.MemoryEpoch) || !f.s.TurnRunning(f.ctx, turn) {
		t.Fatal("persona publication invalidated running turn")
	}
	before := active.Version
	p.Version = before
	p.Core = "更新后的测试人设"
	if w = request("POST", "/api/admin/personas", p, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	active, err = s.Active(f.ctx)
	if err != nil || active.Version == before || active.Core != p.Core {
		t.Fatal("edit did not advance version", active, err)
	}
	models := store.Models{Pool: f.pool}
	previous, err := models.Active(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = models.Activate(f.ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = models.Activate(context.Background(), previous.ID, "cleanup") })
	gateway := model.New(models, personaCapture(func(_ context.Context, _ model.Target, m []model.Message, _ int) (model.Result, error) {
		if !strings.HasPrefix(m[0].Text, p.Core) {
			t.Error("stale persona prefix")
		}
		return model.Result{Text: "好呀"}, nil
	}), model.Uniform(model.Target{Provider: "fixture", Model: "chat"}), map[string]bool{"fixture": true})
	gateway.Personas = s
	if _, err = gateway.Chat(f.ctx, turn.ID, []model.Message{{Role: "user", Kind: "dialogue", Text: "你好"}}, nil); err != nil {
		t.Fatal(err)
	}
	var audited string
	if err = f.pool.QueryRow(f.ctx, `SELECT personality_version FROM model_calls WHERE turn_id=$1 ORDER BY id DESC LIMIT 1`, turn.ID).Scan(&audited); err != nil || audited != active.Version {
		t.Fatal("wrong audited persona version", audited, err)
	}
	if w = request("DELETE", "/api/admin/personas/"+p.ID, nil, true); w.Code != 400 {
		t.Fatal("deleted active persona", w.Code)
	}
	if w = request("POST", "/api/admin/personas/"+original.ID+"/activate", map[string]any{}, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request("DELETE", "/api/admin/personas/"+p.ID, nil, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.n(`SELECT count(*) FROM personas WHERE is_active`) != 1 || f.n(`SELECT count(*) FROM audit_log WHERE object_kind='persona' AND object_key='persona-test'`) < 3 {
		t.Fatal("active uniqueness or audit missing")
	}
	if w = request("GET", "/api/admin/personas", nil, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"active_id":"`+original.ID+`"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	f.sql(`UPDATE personas SET is_active=false WHERE is_active`)
	fallback, err := s.Active(f.ctx)
	if err != nil || fallback != prompt.DefaultPersona() {
		t.Fatal("default fallback", fallback, err)
	}
	if err = s.Activate(f.ctx, original.ID, "test"); err != nil {
		t.Fatal(err)
	}
	f.finish(turn, "")
}

func contextText(messages []model.Message) string {
	var text strings.Builder
	for _, m := range messages {
		text.WriteString(m.Text)
		text.WriteByte('\n')
	}
	return text.String()
}

// Decode only the user data boundary when a fake provider needs an exact input.
func dialogueText(m model.Message) string {
	text := m.Text
	for _, tag := range []string{"current_user_message", "user_message"} {
		if _, tail, ok := strings.Cut(text, "<"+tag+" "); ok {
			if _, body, ok := strings.Cut(tail, ">"); ok {
				if body, _, ok := strings.Cut(body, "</"+tag+">"); ok {
					text = strings.NewReplacer("&lt;", "<", "&gt;", ">").Replace(body)
				}
			}
		}
	}
	if strings.HasPrefix(text, "[") {
		if _, body, ok := strings.Cut(text, "]: "); ok {
			text = body
		}
	}
	return text
}
