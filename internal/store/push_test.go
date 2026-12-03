package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

type pushPolicyQuery struct {
	banned bool
	err    error
	calls  int
	query  string
	args   []any
}

func (q *pushPolicyQuery) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	q.calls++
	q.query = query
	q.args = args
	return q
}
func (q *pushPolicyQuery) Scan(dest ...any) error {
	if q.err == nil {
		*dest[0].(*bool) = q.banned
	}
	return q.err
}

func TestPushTargetBoundaries(t *testing.T) {
	policy := qq.Policy{DisabledGroups: map[string]bool{"30002": true}}
	for _, tc := range []struct {
		name, kind, target string
		friends            []string
		banned, allowed    bool
		queries            int
	}{
		{"admin", "dm", "10001", nil, false, true, 1},
		{"negative-admin", "dm", "10001", nil, true, false, 1},
		{"friend", "dm", "20001", []string{"20001"}, false, true, 1},
		{"negative-friend", "dm", "20001", []string{"20001"}, true, false, 1},
		{"non-friend", "dm", "20002", []string{"20001"}, false, false, 0},
		{"group", "group", "30001", nil, false, true, 1},
		{"negative-group", "group", "30001", nil, true, false, 1},
		{"disabled-group", "group", "30002", nil, false, false, 0},
		{"invalid-kind", "temp", "30001", nil, false, false, 0},
		{"invalid-id", "dm", "0", nil, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &pushPolicyQuery{banned: tc.banned}
			allowed, err := pushTargetAllowed(t.Context(), q, "source-1", "90001", "10001", tc.kind, tc.target, policy, tc.friends)
			if err != nil || allowed != tc.allowed || q.calls != tc.queries {
				t.Fatal(allowed, err, q.calls)
			}
			if q.calls > 0 {
				if strings.Contains(q.query, "briefing_recipients") {
					t.Fatal("external plugin requires a briefing subscription")
				}
				if tc.kind == "dm" {
					if q.args[0] != "source-1" || q.args[1] != tc.target {
						t.Fatal(q.args)
					}
				} else if q.args[0] != "qq:90001:group:"+tc.target {
					t.Fatal("group scope lost", q.args)
				}
			}
		})
	}
	q := &pushPolicyQuery{err: errors.New("database unavailable")}
	if allowed, err := pushTargetAllowed(t.Context(), q, "source-1", "90001", "10001", "dm", "10001", policy, nil); err == nil || allowed {
		t.Fatal("database failure allowed send", allowed, err)
	}
}
