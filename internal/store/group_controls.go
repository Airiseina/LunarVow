package store

import (
	"context"
	"lunarvow/internal/qq"
)

func (r Relations) SetGroupProactive(ctx context.Context, id string, optout bool) error {
	if !qq.ID(id).Positive() {
		return ErrRelationInput
	}
	_, err := r.Pool.Exec(ctx, `UPDATE qq_group_activity g SET proactive_optout=$2 FROM threads t WHERE t.id=g.thread_id AND t.logical_key=$1`, "qq:"+r.Account+":group:"+id, optout)
	return err
}
