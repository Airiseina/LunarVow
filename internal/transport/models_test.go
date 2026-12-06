package transport

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/store"
)

type revisionDeleteFixture struct{ calls int }

func (f *revisionDeleteFixture) DeleteRevision(ctx context.Context, id int64, actor string) error {
	f.calls++
	if _, ok := ctx.Deadline(); !ok {
		panic("missing timeout")
	}
	if actor != "admin:fixture" {
		panic("missing actor")
	}
	switch id {
	case 1:
		return store.InputError("不能删除当前正在生效的版本")
	case 2:
		return pgx.ErrNoRows
	}
	return nil
}
func TestModelRevisionDeleteValidatesIDAndMapsResults(t *testing.T) {
	f := &revisionDeleteFixture{}
	r := gin.New()
	registerModelRevisionDelete(r.Group("/api/admin"), f, "admin:fixture")
	for _, tc := range []struct {
		id      string
		status  int
		message string
	}{
		{"0", 400, "正整数"}, {"-1", 400, "正整数"}, {"bad", 400, "正整数"},
		{"1", 400, "不能删除当前正在生效的版本"}, {"2", 404, "版本不存在"}, {"3", 200, `"deleted":true`},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/admin/models/revisions/"+tc.id, nil))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(tc.id, w.Code, w.Body.String())
		}
	}
	if f.calls != 3 {
		t.Fatal(f.calls)
	}
}
