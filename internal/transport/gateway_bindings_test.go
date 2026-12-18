package transport

import (
	"context"
	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"net/http/httptest"
	"strings"
	"testing"
)

type bindingFixture struct {
	op, id, reviewer string
	input            store.BindingInput
}

func (f *bindingFixture) GatewayBindings(_ context.Context, status, platform, actor string) (map[string]any, error) {
	return map[string]any{"filter": status + platform + actor}, nil
}
func (f *bindingFixture) ChangeGatewayBinding(_ context.Context, id, op, reviewer string, in store.BindingInput) error {
	f.op, f.id, f.reviewer, f.input = op, id, reviewer, in
	if in.Actor == "59" {
		return store.InputError("好感度不足 60")
	}
	return nil
}

func TestGatewayBindingsAPI(t *testing.T) {
	f := &bindingFixture{}
	r := gin.New()
	const base = "/api/admin/gateway/bindings"
	registerGatewayBindings(r.Group(base), f, "admin:fixture")
	send := func(method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, base+path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(send("GET", "?status=pending&platform=bilibili&qq_actor_id=42", "", 200), "pendingbilibili42") {
		t.Fatal("filters")
	}
	send("POST", "", `{"qq_actor_id":"59"}`, 400)
	send("POST", "", `{"gateway_source_id":"source","external_user_id":"peer","qq_actor_id":"60"}`, 200)
	if f.op != "create" || f.input.Peer != "peer" || f.input.Source != "source" {
		t.Fatal(f)
	}
	for _, op := range []string{"approve", "reject", "revoke"} {
		send("POST", "/id/"+op, "", 200)
		if f.op != op || f.id != "id" || f.reviewer != "admin:fixture" {
			t.Fatal(f)
		}
	}
	send("PUT", "/id/settings", `{"video_forward_target":"client"}`, 200)
	if f.op != "settings" || f.input.Target != "client" {
		t.Fatal(f)
	}
}
