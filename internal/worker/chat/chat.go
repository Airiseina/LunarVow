// Package chat generates a reply inside the originating QQ turn.
package chat

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/telemetry"

	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/sticker"
)

type Worker struct {
	ForwardVideo func(context.Context, *store.Turn, []model.Message, bool) string
	VideoContext func(context.Context, qq.Message) (string, bool, bool)
	Gateway      *model.Gateway
	Policy       qq.Policy
	Friends      func(context.Context) ([]string, error)
	Download     func(context.Context, qq.Segment) ([]byte, error)
	ReadFile     readFile
	ReadForward  func(context.Context, string) ([]napcat.ForwardNode, error)
	Log          *slog.Logger
	RSI          *store.RSI
	GroupNames   func(context.Context, string) map[string]string
}

type turnLedger interface {
	chatImageStore
	ChatFiles(context.Context, *store.Turn) ([]store.ChatImage, error)
	ReplyAllowed(context.Context, string, string, string, string, redline.Level) (bool, error)
	TurnParticipationActive(context.Context, *store.Turn, qq.Policy) (bool, error)
	TurnRunning(context.Context, *store.Turn) bool
	MemoryCurrent(context.Context, string, string, int64) bool
	ClaimTurnExtraction(context.Context, string, *store.Turn, ...time.Duration) (*store.Extraction, error)
	TurnExtractionRunning(context.Context, *store.Turn) bool
	ExtractionActive(context.Context, *store.Extraction) bool
	CompleteExtraction(context.Context, *store.Extraction, bool, error) error
	PrepareContext(context.Context, *store.Turn) ([]model.Message, error)
	FinishTurn(context.Context, *store.Turn, string, string, qq.Policy) error
}

func (w Worker) Run(ctx context.Context, ledger turnLedger, t *store.Turn) {
	ctx, turnSpan := telemetry.Root(ctx, "chat.turn", "chat",
		attribute.String("turn_id", t.ID), attribute.String("thread_id", t.Thread),
		attribute.String("event_id", t.Event), attribute.StringSlice("event_ids", t.EventIDs),
		attribute.Bool("proactive", t.Proactive), attribute.String("schedule_kind", t.ScheduleKind))
	defer turnSpan.End()
	t.SendMedia = w.Policy.SendMedia
	run, stop := context.WithTimeout(ctx, 90*time.Second)
	if t.Deadline != nil {
		withDeadline, cancelDeadline := context.WithDeadline(run, *t.Deadline)
		defer cancelDeadline()
		run = withDeadline
	}
	defer stop()
	if t.Message.Kind == "group" && w.GroupNames != nil {
		call, cancel := context.WithTimeout(run, 2*time.Second)
		t.GroupNames = w.GroupNames(call, t.Message.Group)
		cancel()
	}
	if t.Message.Kind == "group" && t.GroupNames[w.Policy.Account] == "" && w.Gateway != nil {
		if p, err := w.Gateway.ActivePersona(run); err == nil {
			if t.GroupNames == nil {
				t.GroupNames = map[string]string{}
			}
			t.GroupNames[w.Policy.Account] = p.Name
		}
	}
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
		prepare, span := telemetry.Start(db, "chat.prepare_context")
		input, err = ledger.PrepareContext(prepare, t)
		telemetry.End(span, err, "history_unavailable")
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
	mediaKey := t.Message.Account + "\x00" + t.Thread
	complain := false
	switch {
	case !w.Policy.CanSend(t.Message.Kind, t.Message.Group) || (err == nil && !permitted):
		code = "policy_revoked"
	case err != nil:
		code = "history_unavailable"
	case len(input) == 0:
		code = "empty_input"
	default:
		canShare := w.ForwardVideo != nil && !t.Proactive && t.Message.Kind == "dm"
		if canShare && active(run) {
			if input[0].Context != nil {
				input[0].Context.CanShareVideo = true
			}
			text = w.ForwardVideo(run, t, input, false)
			if t.VideoFeed != "" {
				input = append(input, model.Message{Role: "user", Kind: "context", Text: t.VideoFeed})
			}
			if text != "" {
				break
			}
		}

		track := !t.Proactive || t.EventKind == "qq_message"
		var attempted, videoOK bool
		if w.VideoContext != nil && track {
			var video string
			video, attempted, videoOK = w.VideoContext(run, t.Message)
			if videoOK {
				input = append(input, model.Message{Role: "user", Kind: "context", Text: video})
			}
		}
		var plain []model.Message
		input, plain = w.withImages(run, ledger, t, input, active)
		if track && (attempted || plain != nil) {
			text, complain, err = w.mediaReply(run, t, input, active, mediaKey, plain, attempted, videoOK)
			if text == "" {
				t.ParticipationAction, t.ParticipationAngle = "", ""
			}
		} else {
			text, err = w.Gateway.Chat(run, t.ID, input, active)
		}
		if canShare && err == nil && model.VideoShareIntent(text) {
			t.VideoReply = text
			text = ""
			if active(run) {
				text = w.ForwardVideo(run, t, input, true)
			}
		}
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
	if v := t.ScheduledVideo; v != nil && text != "" && code == "" {
		if t.Message.Kind == "dm" || t.Message.Kind == "group" {
			t.VideoShare = &qq.VideoShare{Title: v.Title, Note: videoNote(text), URL: v.URL, PicURL: v.PicURL}
		}
		if !strings.Contains(text, v.Title) {
			text = v.Title + "\n" + text
		}
		if !strings.Contains(text, v.URL) {
			text += "\n" + v.URL
		}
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
	if t.Proactive && t.Message.Kind == "group" && t.EventKind == "qq_message" && text != "" && w.Gateway != nil {
		if reader, ok := ledger.(groupFreshnessStore); ok && staleDraft(run, reader, t, text, w.Gateway.GroupDraftStale) {
			text = ""
		}
	}
	stop()
	<-watchDone
	// A veto applies to every action, including an earlier sticker suggestion.
	if t.Proactive && t.Message.Kind == "group" && text == "" {
		t.ParticipationAction, t.ParticipationAngle = "", ""
	}
	db, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	finish, span := telemetry.Start(db, "chat.finish_turn")
	if err = ledger.FinishTurn(finish, t, text, code, w.Policy); err != nil {
		w.Log.WarnContext(finish, "聊天结果保存失败", "code", "database_unavailable")
		code = "database_unavailable"
	} else if complain && code == "" && text != "" {
		qqMedia.ConfirmComplained(mediaKey)
	}
	telemetry.End(span, err, "database_unavailable")
	telemetry.Fail(turnSpan, code, "")
}

var videoNoteURL = regexp.MustCompile(`(?i)https?://[a-z0-9._~:/?#@!$&'*+=%-]+`)

func videoNote(text string) string {
	text, _ = qq.ExtractPokeIntent(text)
	text, _ = sticker.ExtractIntent(text)
	return strings.TrimSpace(videoNoteURL.ReplaceAllString(text, ""))
}

func (w Worker) analyzeMemory(ctx context.Context, ledger turnLedger, t *store.Turn, files turnFiles) {
	ctx, span := telemetry.Start(ctx, "chat.analyze_memory")
	defer span.End()
	// Cap total pre-chat extraction wait so slow memory models never starve the 90s chat reply budget;
	// any remaining or timed-out jobs are asynchronously completed by background extractLoop workers.
	memCtx, memStop := context.WithTimeout(ctx, 20*time.Second)
	defer memStop()
	for memCtx.Err() == nil {
		x, err := ledger.ClaimTurnExtraction(memCtx, "chat-memory:"+t.ID, t, 45*time.Second)
		if err != nil {
			telemetry.Fail(span, "claim_extraction_failed", "")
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
			if err != nil {
				telemetry.Fail(span, "complete_extraction_failed", "")
			} else {
				telemetry.Fail(span, model.Code(modelErr), "")
			}
			return
		}
	}
}

func (w Worker) mediaReply(ctx context.Context, t *store.Turn, input []model.Message, active func(context.Context) bool, key string, plain []model.Message, videoAttempt, videoOK bool) (string, bool, error) {
	if ctx.Err() != nil || !active(ctx) {
		return "", false, context.Canceled
	}
	failedVideo := videoAttempt && !videoOK
	if failedVideo {
		input = stripTurnMedia(input, t, false, true)
	}
	images := slices.ContainsFunc(input, func(m model.Message) bool { return m.ImageData != "" || len(m.Images) > 0 })
	retry := true
	if images {
		vision := input
		if qqMedia.NeedsRecoveryHint(key) {
			vision = append(vision, model.RuntimeMessage(MediaRecoveryHint))
		}
		text, err := w.Gateway.Chat(ctx, t.ID, vision, active)
		if ctx.Err() != nil || !active(ctx) {
			return "", false, context.Canceled
		}
		if err == nil {
			qqMedia.OnSuccess(key)
			return text, false, nil
		}
		deadline, ok := ctx.Deadline()
		retry = !ok || time.Until(deadline) > 8*time.Second
	}
	if plain != nil {
		input = stripTurnMedia(plain, t, true, failedVideo)
	}
	complain := false
	if videoOK {
		if qqMedia.OnSuccess(key) {
			input = append(input, model.RuntimeMessage(MediaRecoveryHint))
		}
	} else {
		complain = qqMedia.OnFailure(key)
		body := t.Message.Text
		if failedVideo {
			body = qq.WithoutVideoLinks(body)
		}
		if plain != nil {
			body = imagePlaceholder.ReplaceAllString(body, "")
		}
		if strings.TrimSpace(body) == "" && !hasOtherTurnText(input, t) {
			retry = false
		}
	}
	var text string
	var err error
	if retry {
		text, err = w.Gateway.Chat(ctx, t.ID, input, active)
		if ctx.Err() != nil || !active(ctx) {
			return "", false, context.Canceled
		}
		if (images || !videoOK) && err != nil {
			text, err = "", nil
		}
	}
	if complain {
		if err != nil || text == "保持沉默" || model.VideoShareIntent(text) {
			text = ""
		}
		text = strings.TrimSpace(text + "\n" + MediaComplaint)
		err = nil
	}
	return text, complain, err
}

func hasOtherTurnText(input []model.Message, t *store.Turn) bool {
	for _, m := range input {
		if m.Role == "user" && m.Kind != "context" && m.EventID != t.Event && slices.Contains(t.EventIDs, m.EventID) && strings.TrimSpace(m.Text) != "" {
			return true
		}
	}
	return false
}

func stripTurnMedia(input []model.Message, t *store.Turn, images, video bool) []model.Message {
	out := make([]model.Message, 0, len(input))
	for _, m := range input {
		if m.Role == "user" && m.Kind != "context" && (m.EventID == t.Event || slices.Contains(t.EventIDs, m.EventID) || m.ImageData != "") {
			if images {
				m.ImageData, m.Images = "", nil
				m.Text = strings.TrimSpace(imagePlaceholder.ReplaceAllString(m.Text, ""))
				m.OriginalText = strings.TrimSpace(imagePlaceholder.ReplaceAllString(m.OriginalText, ""))
			}
			if video {
				m.Text = qq.WithoutVideoLinks(m.Text)
				m.OriginalText = qq.WithoutVideoLinks(m.OriginalText)
			}
			if m.Text == "" && m.ImageData == "" {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

const imageHint = "本轮带有图片，严禁描述画面外观或当解说员复述图里有什么；直接像熟人扫一眼一样给一句看法、槽点或情绪反应。"

type chatImageStore interface {
	ChatImages(context.Context, *store.Turn) ([]store.ChatImage, error)
	KnownChatSticker(context.Context, string, qq.Segment, []byte) (bool, []string, error)
}

// withImages also returns the pre-vision input when a batch was attempted, so a retry keeps forwards but drops image instructions.
func (w Worker) withImages(ctx context.Context, ledger chatImageStore, t *store.Turn, input []model.Message, active func(context.Context) bool) ([]model.Message, []model.Message) {
	// One budget for the entire batch, leaving time for generation and fallback.
	budget := 25 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-25*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	input, forwardImages := w.withForwards(ctx, ledger, t, input)
	var plain []model.Message
	images, err := ledger.ChatImages(ctx, t)
	if err != nil {
		if w.Log != nil {
			w.Log.WarnContext(ctx, "读取聊天图片元数据失败", "turn", t.ID, "event", t.Event, "err", err)
		}
		for _, seg := range t.Message.Segments {
			if _, ok := sticker.Preview(seg); ok {
				plain = input
				break
			}
		}
	}
	images = append(images, forwardImages...)
	if len(images) == 0 {
		return input, plain
	}
	ctx, span := telemetry.Start(ctx, "chat.prepare_images", attribute.Int("items", len(images)))
	defer span.End()
	return w.prepareImages(ctx, t, input, active, images, ledger.KnownChatSticker), input
}

func (w Worker) prepareImages(ctx context.Context, t *store.Turn, input []model.Message, active func(context.Context) bool, images []store.ChatImage,
	knownSticker func(context.Context, string, qq.Segment, []byte) (bool, []string, error)) []model.Message {
	byEvent := make(map[string][]string)
	labels := make(map[string][]string)
	loaded := 0
	remaining := store.MaxChatVisionTurnBytes
	images = images[:min(20, len(images))]
	edge := 1920
	if len(images) > 10 {
		edge = 1024
	} else if len(images) > 4 {
		edge = 1280
	}
	for i, image := range images {
		if ctx.Err() != nil || w.Download == nil || !active(ctx) {
			break
		}
		// Raw bytes live only inside this call and are released before downloading
		// the next image. The maps retain only compact data URLs.
		perImage := min(store.MaxChatVisionBytes, remaining/(len(images)-i))
		data, label, err := w.prepareImage(ctx, t, image, perImage, knownSticker, edge)
		if err != nil {
			if w.Log != nil {
				// A transport error can include the signed download URL.
				if e, ok := errors.AsType[*url.Error](err); ok {
					err = e.Err
				}
				w.Log.WarnContext(ctx, "准备聊天图片失败", "turn", t.ID, "event", image.Event, "err", err)
			}
			continue
		}
		byEvent[image.Event] = append(byEvent[image.Event], data)
		loaded++
		// Forward placeholders belong to their original speakers' transcript;
		// they must not replace direct-message image placeholders on this event.
		if !image.FromForward {
			labels[image.Event] = append(labels[image.Event], label)
		}
		encoded := data[strings.IndexByte(data, ',')+1:]
		remaining -= len(encoded)/4*3 - (len(encoded) - len(strings.TrimRight(encoded, "=")))
	}
	out := attachChatImages(input, byEvent, labels)
	if loaded == 0 {
		return out
	}
	if t.UserSentSticker {
		return withStickerTurnHint(t, out)
	}
	return append(out, model.RuntimeMessage(imageHint))
}

func (w Worker) prepareImage(ctx context.Context, t *store.Turn, image store.ChatImage, remaining int,
	knownSticker func(context.Context, string, qq.Segment, []byte) (bool, []string, error), edges ...int) (string, string, error) {
	call, cancel := context.WithTimeout(ctx, 20*time.Second)
	raw, err := w.Download(call, image.Reference)
	cancel()
	if err != nil {
		return "", "", err
	}
	known, tags, err := knownSticker(ctx, t.Thread, image.Source, raw)
	if err != nil && w.Log != nil {
		w.Log.WarnContext(ctx, "查询聊天图片表情标签失败", "turn", t.ID, "event", image.Event, "err", err)
	}
	kind := image.Kind
	if sticker.ClassifyMedia(image.Source, raw, known) == "sticker" {
		kind = "sticker"
	}
	if kind == "sticker" {
		t.UserSentSticker = true
	}
	label := sticker.MediaLabel(kind, image.Summary)
	if len(tags) == 0 {
		tags = image.KnownTags
	}
	if kind == "sticker" && len(tags) > 0 {
		label += "（已知标签：" + strings.Join(tags, "、") + "）"
	}
	edge := 1920
	if len(edges) > 0 {
		edge = edges[0]
	}
	data, err := store.PrepareChatVisionImageSized(ctx, raw, edge, remaining)
	raw = nil
	return data, label, err
}

func attachChatImages(input []model.Message, byEvent, labels map[string][]string) []model.Message {
	var out []model.Message
	for _, m := range input {
		data := byEvent[m.EventID]
		if m.Role != "user" || m.Kind == "context" || len(data) == 0 {
			out = append(out, m)
			continue
		}
		m.ImageData = data[0]
		if media := labels[m.EventID]; len(media) > 0 {
			m.Text = annotateImages(m.Text, media)
		}
		m.Images = append([]string(nil), data[1:]...)
		out = append(out, m)
	}
	return out
}

func withStickerTurnHint(t *store.Turn, input []model.Message) []model.Message {
	if !t.UserSentSticker || t.StickerHintInjected {
		return input
	}
	hint := "对方本轮发了表情包/动图，严禁描述画面长什么样；直接顺着情绪吐槽、玩梗、夸一句（如认出角色直接说“初音可爱捏”“可爱捏”等）。"
	for _, m := range input {
		if m.Context != nil && m.Context.StickerHint != "" {
			hint += "合适时可顺手回一张表情包。"
			break
		}
	}
	t.StickerHintInjected = true
	return append(input, model.RuntimeMessage(hint))
}

var imagePlaceholder = regexp.MustCompile(`\[(?:图片|表情包(?:（[^）\]]*）)?)\]`)

func annotateImages(text string, labels []string) string {
	indices := imagePlaceholder.FindAllStringIndex(text, -1)
	var out strings.Builder
	pos := 0
	for i, label := range labels {
		if i < len(indices) {
			out.WriteString(text[pos:indices[i][0]])
			out.WriteString(label)
			pos = indices[i][1]
		} else {
			break
		}
	}
	out.WriteString(text[pos:])
	for _, label := range labels[min(len(indices), len(labels)):] {
		out.WriteString(" " + label)
	}
	return out.String()
}

type groupFreshnessStore interface {
	NewGroupMessages(context.Context, *store.Turn) (string, error)
	MarkGroupStale(context.Context, *store.Turn) error
}

func staleDraft(ctx context.Context, s groupFreshnessStore, t *store.Turn, text string, check func(context.Context, string, string, string) (bool, error)) bool {
	timeout := 8 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline)-2*time.Second)
	}
	if timeout <= 0 {
		return false
	}
	call, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	recent, err := s.NewGroupMessages(call, t)
	if err != nil || recent == "" {
		return false
	}
	stale, err := check(call, t.Message.Text, text, recent)
	if err != nil || !stale {
		return false
	}
	_ = s.MarkGroupStale(ctx, t)
	return true
}
