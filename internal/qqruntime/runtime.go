// Package qqruntime coordinates QQ admission, the PostgreSQL ledger and transport.
package qqruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"lunarvow/internal/model"
	"lunarvow/internal/onebot"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type Runtime struct {
	Client *onebot.Client
	Pool   *pgxpool.Pool
	Policy qq.Policy
	Log    *slog.Logger
	Chat   *model.Gateway
}

func (r Runtime) Run(ctx context.Context) {
	// A failed DB or a pending migration must not block the HTTP status page.
	var ledger *store.QQStore
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		if store.Readiness(r.Pool)(attempt).State == "ready" {
			ledger, _ = store.OpenQQ(attempt, r.Pool, r.Policy.Account)
		}
		cancel()
		if ledger != nil {
			break
		}
		if !pause(ctx, time.Second) {
			return
		}
	}
	if ledger == nil {
		return
	}
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := ledger.Link(attempt, false)
		cancel()
		if err == nil {
			break
		}
		if !pause(ctx, time.Second) {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	senderDone := make(chan struct{})
	go func() { defer close(senderDone); r.sendLoop(ctx, ledger) }()
	var chatDone []chan struct{}
	if r.Chat != nil {
		for range 2 {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			go func() { defer close(done); r.chatLoop(ctx, ledger) }()
		}
	}
	r.Client.Run(ctx, func(ctx context.Context, raw json.RawMessage) error {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		var response onebot.Response
		if json.Unmarshal(raw, &response) == nil && strings.HasPrefix(response.Echo, "action:") {
			id := strings.TrimPrefix(response.Echo, "action:")
			if !validUUID(id) {
				return nil
			}
			state, code, receipt := response.Outcome()
			return ledger.Finish(attempt, id, 0, state, code, receipt)
		}
		m, reason := r.Policy.Normalize(raw)
		if reason != "" {
			return ledger.Filter(attempt, reason)
		}
		_, err := ledger.Accept(attempt, m, r.Policy, r.Chat != nil)
		if err != nil {
			var dbErr *pgconn.PgError
			sqlstate := ""
			if errors.As(err, &dbErr) {
				sqlstate = dbErr.Code
			}
			r.Log.Warn("QQ event persistence failed", "code", "database_write_failed", "sqlstate", sqlstate)
		}
		return err
	}, ledger.Link)
	<-senderDone
	for _, done := range chatDone {
		<-done
	}
}

func (r Runtime) chatLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "chat:" + rand.Text()
	for ctx.Err() == nil {
		db, cancel := context.WithTimeout(ctx, 3*time.Second)
		turn, err := ledger.ClaimTurn(db, worker)
		cancel()
		if err != nil {
			r.Log.Warn("chat claim failed", "code", "database_unavailable")
			if !pause(ctx, time.Second) {
				return
			}
			continue
		}
		if turn == nil {
			if !pause(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		r.runTurn(ctx, ledger, turn)
	}
}
func (r Runtime) runTurn(ctx context.Context, ledger *store.QQStore, t *store.Turn) {
	run, stop := context.WithTimeout(ctx, 50*time.Second)
	if t.Deadline != nil {
		withDeadline, cancelDeadline := context.WithDeadline(run, *t.Deadline)
		defer cancelDeadline()
		run = withDeadline
	}
	defer stop()
	active := func(ctx context.Context) bool {
		db, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		return ledger.TurnRunning(db, t)
	}
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		for pause(run, 300*time.Millisecond) {
			if !active(run) {
				stop()
				return
			}
		}
	}()
	db, cancel := context.WithTimeout(run, 2*time.Second)
	input, err := ledger.ChatHistory(db, t)
	cancel()
	text, code := "", ""
	switch {
	case !r.Policy.CanSend(t.Message.Kind, t.Message.Group):
		code = "policy_revoked"
	case err != nil:
		code = "history_unavailable"
	case len(input) == 0:
		code = "empty_input"
	default:
		text, err = r.Chat.Chat(run, t.ID, input, active)
		code = model.Code(err)
	}
	if code != "" && code != "cancelled" && code != "disabled" && run.Err() == nil {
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
	if err = ledger.FinishTurn(db, t, text, code, r.Policy); err != nil {
		r.Log.Warn("chat completion failed", "code", "database_unavailable")
	}
}
func (r Runtime) sendLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "qq:" + rand.Text()
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := ledger.Recover(attempt)
		cancel()
		if err != nil {
			r.Log.Warn("QQ ledger recovery failed", "code", "database_unavailable")
			if !pause(ctx, time.Second) {
				return
			}
			continue
		}
		if !r.Client.Ready() {
			if !pause(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		attempt, cancel = context.WithTimeout(ctx, 3*time.Second)
		delivery, err := ledger.Claim(attempt, worker, r.Policy)
		cancel()
		if err != nil {
			r.Log.Warn("QQ outbox claim failed", "code", "database_unavailable")
		}
		if delivery == nil {
			if !pause(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		var params map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(delivery.Payload)))
		decoder.UseNumber()
		state, code, receipt := "not_sent", "invalid_payload", ""
		if delivery.ExpiresAt == nil || !time.Now().Before(*delivery.ExpiresAt) {
			code = "delivery_expired"
		} else if decoder.Decode(&params) == nil {
			send, cancel := context.WithDeadline(ctx, *delivery.ExpiresAt)
			response, attempted, err := r.Client.Send(send, delivery.Operation, params, "action:"+delivery.ActionID)
			cancel()
			switch {
			case err == nil:
				state, code, receipt = response.Outcome()
			case attempted:
				state, code = "unknown", "receipt_not_observed"
			default:
				state, code = "not_sent", "not_submitted"
			}
		}
		// Persist uncertainty even during shutdown; the process is allowed 12 s in Compose.
		finishCtx, finishCancel := context.WithTimeout(context.Background(), 3*time.Second)
		err = ledger.Finish(finishCtx, delivery.ActionID, delivery.Fence, state, code, receipt)
		finishCancel()
		if err != nil {
			r.Log.Warn("QQ delivery outcome not persisted", "code", "database_unavailable")
		}
		if state == "unknown" {
			r.Log.Warn("QQ delivery requires verification", "action_id", delivery.ActionID, "code", code)
		}
	}
}
func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
