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
	"lunarvow/internal/task"
)

type Runtime struct {
	Client  *onebot.Client
	Pool    *pgxpool.Pool
	Policy  qq.Policy
	Log     *slog.Logger
	Chat    *model.Gateway
	Lookup  task.Lookup
	AdminID string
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
		// Drain persisted route decisions back to normal chat if lookup was disabled.
		if r.Lookup != nil {
			for range 2 {
				done := make(chan struct{})
				chatDone = append(chatDone, done)
				go func() { defer close(done); r.taskLoop(ctx, ledger) }()
			}
		}
		done := make(chan struct{})
		chatDone = append(chatDone, done)
		go func() { defer close(done); r.routeLoop(ctx, ledger) }()
		maintenanceDone := make(chan struct{})
		chatDone = append(chatDone, maintenanceDone)
		go func() {
			defer close(maintenanceDone)
			worker := "memory:" + rand.Text()
			for pause(ctx, 10*time.Second) {
				db, cancel := context.WithTimeout(ctx, 2*time.Second)
				err := ledger.MaintainMemory(db)
				cancel()
				if err != nil && ctx.Err() == nil {
					r.Log.Warn("memory maintenance failed", "code", "database_unavailable")
				}
				db, cancel = context.WithTimeout(ctx, 2*time.Second)
				x, err := ledger.ClaimExtraction(db, worker)
				cancel()
				if err != nil || x == nil {
					continue
				}
				call, stop := context.WithTimeout(ctx, 10*time.Second)
				allowed := false
				if x.Value != "" && ledger.MemoryCurrent(call, x.Epoch) {
					allowed, _ = r.Chat.AllowMemory(call, x.Event, x.Value)
				}
				stop()
				db, cancel = context.WithTimeout(ctx, 2*time.Second)
				_ = ledger.CompleteExtraction(db, x, allowed)
				cancel()
			}
		}()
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
		var err error
		if r.Chat != nil {
			_, err = ledger.AcceptChat(attempt, m, r.Policy, store.ChatIngress{LookupEnabled: r.Lookup != nil, AdminID: r.AdminID})
		} else {
			_, err = ledger.Accept(attempt, m, r.Policy)
		}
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

func (r Runtime) taskLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "task:" + rand.Text()
	for ctx.Err() == nil {
		db, cancel := context.WithTimeout(ctx, 2*time.Second)
		run, err := ledger.ClaimTask(db, worker)
		cancel()
		if err != nil {
			r.Log.Warn("task claim failed", "code", "database_unavailable")
		}
		if run == nil {
			if !pause(ctx, 350*time.Millisecond) {
				return
			}
			continue
		}
		r.runTask(ctx, ledger, run)
	}
}
func (r Runtime) runTask(ctx context.Context, ledger *store.QQStore, run *store.TaskRun) {
	step, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for pause(step, 3*time.Second) {
			db, stop := context.WithTimeout(step, time.Second)
			ok, err := ledger.RenewTask(db, run)
			stop()
			if err != nil || !ok {
				cancel()
				return
			}
		}
	}()
	answer := "这次没能完成联网查询。"
	failed := true
	if !run.Exhausted && r.Policy.CanSend(run.Destination.Kind, run.Destination.Group) {
		call, stop := context.WithTimeout(step, 8*time.Second)
		hits, err := r.Lookup.Search(call, run.Query)
		stop()
		if err == nil {
			evidence := task.Format(hits)
			if evidence != "" {
				answer = "我找到这些公开资料：\n\n" + evidence
				failed = false
			} else {
				answer = "没找到可以引用的资料。"
			}
		}
	}
	if step.Err() == nil {
		db, stop := context.WithTimeout(step, 2*time.Second)
		_, err := ledger.FinishTask(db, run, answer, failed, r.Policy)
		stop()
		if err != nil {
			r.Log.Warn("task checkpoint failed", "code", "database_unavailable")
		}
	}
	cancel()
	<-done
}
func (r Runtime) routeLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "router:" + rand.Text()
	for ctx.Err() == nil {
		db, cancel := context.WithTimeout(ctx, 2*time.Second)
		run, err := ledger.ClaimRoute(db, worker)
		cancel()
		if err != nil {
			r.Log.Warn("router claim failed", "code", "database_unavailable")
		}
		if run == nil {
			if !pause(ctx, 350*time.Millisecond) {
				return
			}
			continue
		}
		d := task.Decision{Kind: "chat"}
		if r.Lookup != nil && !run.Exhausted && r.Policy.CanSend(run.Message.Kind, run.Message.Group) &&
			(run.Message.Kind != "group" || time.Since(run.Received) < 60*time.Second) {
			call, stop := context.WithTimeout(ctx, 10*time.Second)
			result, err := r.Chat.Route(call, run.Event, run.Message.Text)
			stop()
			if err == nil {
				d = result
			} else {
				r.Log.Info("router fell back to chat", "code", model.Code(err))
			}
		}
		db, cancel = context.WithTimeout(ctx, 2*time.Second)
		err = ledger.FinishRoute(db, run, d, r.Policy, r.Lookup != nil)
		cancel()
		if err != nil {
			r.Log.Warn("router result could not be committed", "code", "database_unavailable")
		}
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
	db, cancel := context.WithTimeout(run, 2*time.Second)
	input, err := ledger.PrepareContext(db, t)
	cancel()
	active := func(ctx context.Context) bool {
		db, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		return ledger.TurnRunning(db, t) && (t.MemoryEpoch == 0 || ledger.MemoryCurrent(db, t.MemoryEpoch))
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
		activeCtx, stop := context.WithTimeout(ctx, time.Second)
		active, activeErr := ledger.TaskDeliveryActive(activeCtx, delivery)
		stop()
		if delivery.ExpiresAt == nil || !time.Now().Before(*delivery.ExpiresAt) {
			code = "delivery_expired"
		} else if activeErr != nil {
			code = "task_permission_unavailable"
		} else if !active {
			code = "task_revision_revoked"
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
