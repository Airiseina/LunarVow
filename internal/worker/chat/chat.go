// Package chat generates a reply inside the originating QQ turn.
package chat

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/store"
)

type Worker struct {
	Gateway *model.Gateway
	Policy  qq.Policy
	Friends func(context.Context) ([]string, error)
	Log     *slog.Logger
}

func (w Worker) Run(ctx context.Context, ledger *store.QQStore, t *store.Turn) {
	run, stop := context.WithTimeout(ctx, 50*time.Second)
	if t.Deadline != nil {
		withDeadline, cancelDeadline := context.WithDeadline(run, *t.Deadline)
		defer cancelDeadline()
		run = withDeadline
	}
	defer stop()
	db, cancel := context.WithTimeout(run, 5*time.Second)
	permitted, err := ledger.ReplyAllowed(db, t.Message.Kind, t.Message.Actor, t.Message.Group, w.Policy.AdminID, redline.Clear)
	if err == nil && permitted && t.Proactive {
		permitted, err = ledger.TurnParticipationActive(db, t, w.Policy)
		if err == nil && permitted && t.Message.Kind == "dm" {
			var friends []string
			friends, err = w.Friends(db)
			permitted = err == nil && slices.Contains(friends, t.Message.Actor)
		}
	}
	var input []model.Message
	if err == nil && permitted {
		input, err = ledger.PrepareContext(db, t)
		if len(input) > 0 && t.Proactive && t.Message.Kind == "group" {
			input = append([]model.Message{{Role: "system", Text: "这是一次可选的群聊插话。结合当前发言者和话题判断是否值得接话。如果已经有人回答、涉及隐私或没有合适回应，只输出「保持沉默」。"}}, input...)
		}
	}
	cancel()
	active := func(ctx context.Context) bool {
		db, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if !ledger.TurnRunning(db, t) || (t.MemoryEpoch != 0 && !ledger.MemoryCurrent(db, t.MemoryEpoch)) {
			return false
		}
		if allowed, err := ledger.ReplyAllowed(db, t.Message.Kind, t.Message.Actor, t.Message.Group, w.Policy.AdminID, redline.Clear); err != nil || !allowed {
			return false
		}
		if t.Proactive {
			allowed, err := ledger.TurnParticipationActive(db, t, w.Policy)
			return err == nil && allowed
		}
		return true
	}
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-ticker.C:
				if !active(run) {
					stop()
					return
				}
			}
		}
	}()
	text, code := "", ""
	switch {
	case !w.Policy.CanSend(t.Message.Kind, t.Message.Group) || (err == nil && !permitted):
		code = "policy_revoked"
	case err != nil:
		code = "history_unavailable"
	case len(input) == 0:
		code = "empty_input"
	default:
		text, err = w.Gateway.Chat(run, t.ID, input, active)
		code = model.Code(err)
		if err == nil && len(t.Lookup.Links) > 0 {
			for _, link := range t.Lookup.Links {
				if !strings.Contains(text, link) {
					text += "\n" + link
				}
			}
		}
	}
	if t.Proactive && (code != "" || text == qq.FixedReply || strings.Contains(text, "保持沉默")) {
		text = ""
	}
	if !t.Proactive && code != "" && code != "cancelled" && code != "disabled" && code != "policy_revoked" && run.Err() == nil {
		text = "这次没能生成回复，可以稍后再试。"
	}
	if run.Err() != nil {
		text = ""
		if code == "" {
			code = model.Code(run.Err())
		}
	}
	stop()
	<-watchDone
	db, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err = ledger.FinishTurn(db, t, text, code, w.Policy); err != nil {
		w.Log.Warn("chat completion failed", "code", "database_unavailable")
	}
}
