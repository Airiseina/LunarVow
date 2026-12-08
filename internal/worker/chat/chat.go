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
	Gateway  *model.Gateway
	Policy   qq.Policy
	Friends  func(context.Context) ([]string, error)
	Download func(context.Context, qq.Segment) ([]byte, error)
	ReadFile readFile
	Log      *slog.Logger
	RSI      *store.RSI
}

func (w Worker) Run(ctx context.Context, ledger *store.QQStore, t *store.Turn) {
	t.SendMedia = w.Policy.SendMedia
	run, stop := context.WithTimeout(ctx, 90*time.Second)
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
	var files turnFiles
	if err == nil && permitted {
		cancel()
		files = w.readFiles(run, ledger, t)
		w.analyzeMemory(run, ledger, t, files)
		db, cancel = context.WithTimeout(run, 8*time.Second)
		input, err = ledger.PrepareContext(db, t)
		input = withFileContext(input, files)
	}
	cancel()
	active := func(ctx context.Context) bool {
		db, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if !ledger.TurnRunning(db, t) || (t.MemoryEpoch != 0 && !ledger.MemoryCurrent(db, t.Thread, t.Message.Actor, t.MemoryEpoch)) {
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
		input = w.withImages(run, ledger, t, input, active)
		text, err = w.Gateway.Chat(run, t.ID, input, active)
		code = model.Code(err)
		if err == nil && text != "" && t.Proactive && t.ScheduleKind != "reminder" && w.RSI.ProactiveGate(run) {
			// Preserve enough of the turn's deadline to send the existing draft
			// when the optional reviewer times out.
			if deadline, ok := run.Deadline(); !ok || time.Until(deadline) > 8*time.Second {
				if suppress, e := w.Gateway.CritiqueProactive(run, t.ID, input, text, active); e == nil && suppress {
					text = ""
				}
			}
		}
	}
	if t.Proactive && strings.TrimSpace(text) == "保持沉默" {
		w.Log.InfoContext(ctx, "机器人自主决定本轮保持沉默", "thread", t.Thread, "score", t.ParticipationScore)
	}
	if t.Proactive && (code != "" || text == qq.FixedReply || strings.TrimSpace(text) == "保持沉默") {
		text = ""
	}
	if !t.Proactive && code != "" && code != "cancelled" && code != "disabled" && code != "policy_revoked" && run.Err() == nil {
		text = "刚刚有点走神，你再说一遍？"
	}
	if run.Err() != nil {
		text = ""
		if code == "" {
			code = model.Code(run.Err())
		}
	}
	if t.ScheduleKind == "reminder" && permitted && (text == "" || strings.TrimSpace(text) == "保持沉默") && code != "policy_revoked" && code != "cancelled" {
		text = "提醒一下：" + t.ScheduleSummary
		code = ""
	}
	stop()
	<-watchDone
	db, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err = ledger.FinishTurn(db, t, text, code, w.Policy); err != nil {
		w.Log.Warn("聊天结果保存失败", "code", "database_unavailable")
	}
}

func (w Worker) analyzeMemory(ctx context.Context, ledger *store.QQStore, t *store.Turn, files turnFiles) {
	// Cap total pre-chat extraction wait so slow memory models never starve the 90s chat reply budget;
	// any remaining or timed-out jobs are asynchronously completed by background extractLoop workers.
	memCtx, memStop := context.WithTimeout(ctx, 20*time.Second)
	defer memStop()
	for memCtx.Err() == nil {
		x, err := ledger.ClaimTurnExtraction(memCtx, "chat-memory:"+t.ID, t, 45*time.Second)
		if err != nil {
			return
		}
		if x == nil {
			running := ledger.TurnExtractionRunning(memCtx, t)
			if !running {
				return
			}
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-memCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		if text := fileText(files[x.Event]); text != "" {
			x.Input.Attachments = []string{text}
		}
		x.Decision, err = w.Gateway.AnalyzeMemory(memCtx, x.Event, x.Input, func(c context.Context) bool { return ledger.ExtractionActive(c, x) })
		modelErr := err
		if modelErr != nil {
			w.Log.WarnContext(ctx, "记忆提炼调用失败", "event", x.Event, "code", model.Code(modelErr))
		}
		db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		err = ledger.CompleteExtraction(db, x, modelErr == nil, modelErr)
		cancel()
		if err != nil || modelErr != nil {
			return
		}
	}
}

func (w Worker) withImages(ctx context.Context, ledger *store.QQStore, t *store.Turn, input []model.Message, active func(context.Context) bool) []model.Message {
	images, err := ledger.ChatImages(ctx, t)
	if err != nil || len(images) == 0 {
		return input
	}
	byEvent := make(map[string][]string)
	for _, image := range images {
		if w.Download == nil || !active(ctx) {
			break
		}
		call, cancel := context.WithTimeout(ctx, 20*time.Second)
		raw, err := w.Download(call, image.Reference)
		cancel()
		if err != nil {
			continue
		}
		data, err := store.ChatImageData(raw)
		if err == nil {
			byEvent[image.Event] = append(byEvent[image.Event], data)
		}
	}
	var out []model.Message
	for _, m := range input {
		data := byEvent[m.EventID]
		if m.Role != "user" || m.Kind == "context" || len(data) == 0 {
			out = append(out, m)
			continue
		}
		m.ImageData = data[0]
		m.Images = append([]string(nil), data[1:]...)
		out = append(out, m)
	}
	if len(byEvent) == 0 {
		out = append(out, model.RuntimeMessage("当前消息带有图片，但这次未能读取图片内容。"))
	}
	return out
}
