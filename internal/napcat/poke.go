package napcat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"lunarvow/internal/qq"
)

func (c *Client) Poke(ctx context.Context, kind, groupID, userID string) error {
	if !qq.ID(userID).Positive() {
		return fmt.Errorf("invalid poke user")
	}
	action := "friend_poke"
	params := map[string]any{"user_id": json.Number(userID)}
	if kind == "group" {
		if !qq.ID(groupID).Positive() {
			return fmt.Errorf("invalid poke group")
		}
		action = "group_poke"
		params["group_id"] = json.Number(groupID)
	}
	for _, name := range []string{action, "send_poke"} {
		r, _, err := c.Send(ctx, name, params, "")
		if err == nil && r.OK() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if name == "send_poke" {
			if err != nil {
				return err
			}
			code := -1
			if r.Retcode != nil {
				code = *r.Retcode
			}
			return &ActionError{Action: name, Retcode: code}
		}
	}
	return nil
}
