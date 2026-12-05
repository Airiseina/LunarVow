package store

import (
	"context"
	"lunarvow/internal/qq"
	"slices"
)

// PushTargetAllowed applies common delivery policy to an external destination.
func (s *QQStore) PushTargetAllowed(ctx context.Context, kind, target string, p qq.Policy, friends []string) (bool, error) {
	return pushTargetAllowed(ctx, s.Pool, s.SourceID, s.Account, s.AdminID, kind, target, p, friends)
}
func pushTargetAllowed(ctx context.Context, q taskQuery, source, account, admin, kind, target string, p qq.Policy, friends []string) (bool, error) {
	if !qq.ID(target).Positive() || !p.CanSend(kind, target) {
		return false, nil
	}
	if kind == "dm" && target != admin && !slices.Contains(friends, target) {
		return false, nil
	}
	var banned bool
	if kind == "dm" {
		err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND score<0)`, source, target).Scan(&banned)
		return err == nil && !banned, err
	}
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key=$1 AND g.score<0)`, "qq:"+account+":group:"+target).Scan(&banned)
	return err == nil && !banned, err
}
