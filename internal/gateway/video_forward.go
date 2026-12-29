package gateway

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode"

	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/router"
	"lunarvow/internal/store"
)

const bindingNotice = "QQ 转发需要已审核的 B 站绑定和好感度至少 60 的 QQ 好友。"

var ErrVideoBinding = errors.New(bindingNotice)

func (r *Runtime) InspectVideoFresh(ctx context.Context, ref VideoRef) (InspectEvidence, error) {
	return r.videos.InspectVideoFresh(ctx, ref)
}

func (r *Runtime) InspectVideo(ctx context.Context, ref VideoRef) (InspectEvidence, error) {
	return r.videos.InspectVideo(ctx, ref)
}
func VideoURL(v VideoRef) string {
	const base = "https://www.bilibili.com/video/"
	var link string
	switch {
	case v.BVID != "":
		link = base + v.BVID
	case v.AID != "":
		link = base + "av" + v.AID
	default:
		return v.URL
	}
	if v.Page > 1 {
		link += "?p=" + strconv.FormatInt(v.Page, 10)
	}
	return link
}

// ResolvedVideo preserves an explicit page, and a usable URL when the locator fails.
func ResolvedVideo(ref VideoRef, meta VideoMetadata) VideoRef {
	if ref.Page == 0 {
		ref.Page = meta.Page
	}
	if meta.BVID != "" {
		ref.BVID, ref.AID, ref.URL = meta.BVID, "", ""
	} else if ref.BVID == "" && meta.AID != "" {
		ref.AID, ref.URL = meta.AID, ""
	}
	return ref
}

func videoShare(v VideoRef, card qq.VideoCard, note string) qq.VideoShare {
	if note == "" {
		note = "看看这个～"
	}
	return qq.VideoShare{Title: strings.TrimSpace(card.Title), Note: note, URL: VideoURL(v), PicURL: qq.NormalizeVideoPic(card.PicURL)}
}

func BilibiliShareMessage(v VideoRef, title, note string) string {
	line := VideoURL(v)
	if line == "" {
		return ""
	}
	title = strings.Join(strings.FieldsFunc(title, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if title != "" {
		line = "【" + title + "】 " + line
	}
	if note = strings.TrimSpace(note); note != "" {
		line += "\n" + note
	}
	return line
}

func videoTarget(text, binding, platform, current string) string {
	text = strings.ToLower(strings.Join(strings.Fields(text), ""))
	for _, ch := range []string{"qq", "b站", "哔哩哔哩"} {
		for _, phrase := range []string{"发我" + ch, "发给我" + ch, "发到" + ch, "发到我的" + ch, ch + "发", "在" + ch + "转", "转到" + ch} {
			if strings.Contains(text, phrase) {
				if ch == "qq" {
					return "qq"
				}
				return "client"
			}
		}
	}
	target := binding
	if target == "" || target == "inherit" {
		target = platform
	}
	if target == "" || target == "auto" {
		return current
	}
	return target
}

func (r *Runtime) pickVideo(ctx context.Context, refs []qq.VideoCard) (VideoRef, qq.VideoCard) {
	if len(refs) == 0 {
		title, url, err := r.db.RecentPublicVideo(ctx)
		if err == nil {
			refs = qq.ExtractBilibiliVideoRefs(qq.Message{Text: url})
			if len(refs) > 0 {
				refs[0].Title = title
			}
		}
	}
	if len(refs) == 0 {
		return VideoRef{}, qq.VideoCard{}
	}
	return r.resolveShare(ctx, videoSelector(refs[0]), refs[0])
}

func (r *Runtime) resolveShare(ctx context.Context, ref VideoRef, card qq.VideoCard) (VideoRef, qq.VideoCard) {
	if card.Title == "" || ref.BVID == "" {
		if ev, err := r.InspectVideo(ctx, ref); err == nil {
			ref = ResolvedVideo(ref, ev.Video)
			card.Title = cmp.Or(ev.Video.Title, card.Title)
			card.PicURL = cmp.Or(qq.NormalizeVideoPic(ev.Video.PicURL), card.PicURL)
		}
	}
	return ref, card
}

func (r *Runtime) queueCard(ctx context.Context, m InboundMessage, p store.GatewayPlatform, dm dmPayload) error {
	if m.MsgKey == "" || m.Seq == "" || m.OccurredAt == nil || m.OccurredAt.IsZero() || p.Protocol != "bilicat.v1" {
		return ErrUnsupported
	}
	st, err := r.db.GetChannelSendState(ctx, m.SourceID, m.PeerID)
	if err != nil {
		return err
	}
	// QQ 转发可复用刚回复过的私信，仍保留非互关限制和其他发送保护。
	if dm.AllowReplied && st.LastConsumedSeq != nil && *st.LastConsumedSeq == m.Seq {
		st.LastConsumedSeq = nil
	}
	if blocked(st, m.Seq) {
		return ErrUnsupported
	}
	dm.Text = strings.TrimSpace(dm.Text)
	return r.enqueueReply(ctx, m, p, dm)
}

func (r *Runtime) forwardVideo(ctx context.Context, m InboundMessage) (bool, error) {
	if m.Platform != "bilibili" {
		return false, nil
	}
	p, ok, err := r.platform(ctx, m.SourceID)
	if err != nil || !ok || m.AccountID != p.AccountID {
		return true, err
	}
	st, err := r.db.GetChannelSendState(ctx, m.SourceID, m.PeerID)
	if err != nil || blocked(st, m.Seq) {
		return true, err
	}
	feedback := func(text string) (bool, error) {
		s := r.hub.Session(m.SourceID)
		if s == nil || !s.HasCapability("dm.text") {
			return true, ErrUnsupported
		}
		return true, r.enqueueReply(ctx, m, p, dmPayload{Text: text})
	}
	b, err := r.db.ApprovedGatewayBinding(ctx, m.SourceID, m.PeerID)
	if err != nil {
		return true, err
	}
	pref := ""
	if b != nil {
		pref = b.VideoForwardTarget
	}
	target := videoTarget(m.Text, pref, p.Settings.VideoForwardTarget, "client")
	if target == "qq" && (b == nil || b.Score < 60) {
		return feedback(bindingNotice)
	}
	refs := dmVideos(m)
	if m.selected != nil {
		refs = []qq.VideoCard{*m.selected}
	}
	if len(refs) == 0 {
		history, err := r.db.ListChannelL0History(ctx, m.SourceID, m.ThreadID, 12)
		if err != nil {
			return true, err
		}
		for i := len(history) - 1; i >= 0 && len(refs) == 0; i-- {
			h := history[i]
			refs = dmVideos(InboundMessage{Platform: m.Platform, Text: h.Text, Attachments: h.Attachments})
		}
	}
	v, card := r.pickVideo(ctx, refs)
	if VideoURL(v) == "" {
		return feedback("没找到那条视频，再发我一下链接吧。")
	}
	if target == "qq" {
		if err := r.sendBound(ctx, *b, videoShare(v, card, m.note), m.EventID); err != nil {
			if errors.Is(err, ErrVideoBinding) {
				return feedback(bindingNotice)
			}
			return feedback("QQ 这边没发成功，等会儿再试试吧。")
		}
		return feedback("已经安排发到你 QQ 啦。")
	}
	return true, r.queueCard(ctx, m, p, dmPayload{Video: &v, Text: strings.TrimSpace(m.note)})
}

func (r *Runtime) sendBound(ctx context.Context, b store.PlatformBinding, share qq.VideoShare, key string) error {
	if r.SendQQ == nil {
		return ErrOffline
	}
	fresh, err := r.db.ApprovedGatewayBinding(ctx, b.GatewaySourceID, b.ExternalUserID)
	if err != nil {
		return err
	}
	if fresh == nil || fresh.ID != b.ID || fresh.Score < 60 || fresh.QQActorID != b.QQActorID {
		return ErrVideoBinding
	}
	return r.SendQQ(ctx, *fresh, share, key)
}

func (r *Runtime) TestQQVideo(ctx context.Context, source, actor string, v VideoRef, note, key string) error {
	if r.QQSource == nil {
		return ErrOffline
	}
	qqSource, err := r.QQSource(ctx)
	if err != nil {
		return err
	}
	b, err := r.db.VideoBinding(ctx, source, qqSource, actor)
	if err != nil {
		return err
	}
	if b == nil {
		return ErrVideoBinding
	}
	v, card := r.resolveShare(ctx, v, qq.VideoCard{})
	return r.sendBound(ctx, *b, videoShare(v, card, note), key)
}

// QQ replies return through FinishTurn, retaining native policy and delivery accounting.
func (r *Runtime) ForwardFromQQ(ctx context.Context, t *store.Turn, input []model.Message, decided bool) string {
	t.VideoShare = nil
	if !decided {
		if !router.MayNeedVideoFeed(t.Message.Text) && !router.MayForwardVideo(t.Message.Text) {
			return ""
		}
		d, err := r.models.RouteGateway(ctx, t.Event, t.Message.Text, func(c context.Context) bool { return c.Err() == nil })
		if err == nil && d.Kind == "video_feed" {
			t.VideoFeed, t.VideoCandidates = r.hub.VideoFeedContext(ctx, "", d.Feed)
			return ""
		}
		if err != nil || d.Kind != "video_forward" {
			return ""
		}
	}
	m := t.Message
	source, err := r.QQSource(ctx)
	if err != nil {
		return "QQ 暂时不可用。"
	}
	b, err := r.db.VideoBinding(ctx, "", source, m.Actor)
	if err != nil {
		return bindingNotice
	}
	var p store.GatewayPlatform
	pref := ""
	if b != nil {
		pref = b.VideoForwardTarget
		p, err = r.db.GetGatewayPlatformBySourceID(ctx, b.GatewaySourceID)
		if err != nil {
			return "没找到绑定的 B 站客户端。"
		}
	}
	target := videoTarget(m.Text, pref, p.Settings.VideoForwardTarget, "qq")
	if target == "client" && (b == nil || b.Score < 60) {
		return bindingNotice
	}
	refs := qq.ExtractBilibiliVideoRefs(m)
	selected, note := selectedVideo(t.VideoReply, input, t.VideoCandidates)
	if selected != nil {
		if selected.BVID == "" {
			return "没找到那条视频，再告诉我一下吧。"
		}
		refs = []qq.VideoCard{*selected}
	}
	if len(refs) == 0 {
		refs, err = r.db.RecentQQVideo(ctx, source, t)
		if err != nil {
			return "没能读到之前那条视频，再发我一下吧。"
		}
	}
	for i := len(input) - 1; i >= 0 && len(refs) == 0; i-- {
		if input[i].Kind != "context" && (input[i].Role == "user" || input[i].Role == "assistant") {
			refs = qq.ExtractBilibiliVideoRefs(qq.Message{Text: input[i].Text})
		}
	}
	v, card := r.pickVideo(ctx, refs)
	if VideoURL(v) == "" {
		return "没找到那条视频，再发我一下链接吧。"
	}
	if target == "qq" {
		if r.QQFriend == nil || !r.QQFriend(ctx, m.Actor) || !r.db.CanShareQQVideo(ctx, source, m.Actor) {
			return "只能分享给好感度至少 60 的 QQ 好友。"
		}
		share := videoShare(v, card, note)
		t.VideoShare = &share
		return share.Text()
	}
	if _, ok, e := r.platform(ctx, b.GatewaySourceID); e != nil || !ok {
		return "B 站客户端离线或没有私信权限。"
	}
	a, event, thread, e := r.db.VideoAnchor(ctx, *b)
	if e != nil {
		return "先在 B 站私信我一下吧，我得有条能回复的消息。"
	}
	msg := InboundMessage{SourceID: b.GatewaySourceID, PeerID: b.ExternalUserID, EventID: event, ThreadID: thread, WireEventID: "qq-video:" + t.ID, MsgKey: a.PlatformMessageID, Seq: a.Seq, OccurredAt: a.PlatformAt}
	if t.MemoryEpoch > 0 {
		msg.sharedBindingID = b.ID
		msg.memoryEpoch = t.MemoryEpoch
	}
	if r.queueCard(ctx, msg, p, dmPayload{Video: &v, Text: strings.TrimSpace(note), AllowReplied: true}) != nil {
		return "B 站这条私信暂时不能回复，重新私信我一下吧。"
	}
	return "已经安排发到 B 站啦。"
}

// Resolve only links present in this turn. An unknown explicit ID must never
// silently substitute a different, newer video.
func selectedVideo(reply string, input []model.Message, candidates []qq.VideoCard) (*qq.VideoCard, string) {
	intent, ok := model.ParseVideoIntent(reply)
	if !ok {
		return nil, ""
	}
	note := bounded(intent.Note, 160)
	for _, v := range candidates {
		if intent.BVID == "" || v.BVID == intent.BVID {
			return &v, note
		}
	}
	if intent.BVID == "" {
		return nil, note
	}
	for i := len(input) - 1; i >= 0; i-- {
		msg := input[i]
		for _, line := range strings.Split(msg.Text, "\n") {
			if !strings.Contains(line, "/video/"+intent.BVID) {
				continue
			}
			for _, v := range qq.ExtractBilibiliVideoRefs(qq.Message{Text: line}) {
				if intent.BVID == v.BVID {
					return &v, note
				}
			}
		}
	}
	return &qq.VideoCard{}, note
}
