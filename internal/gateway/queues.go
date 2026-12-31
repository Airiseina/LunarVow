package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/router"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
)

// Only source notifications live in memory. Coalesce duplicates and rotate
// successful sources to the tail so one hot source cannot occupy the buffer.
type GatewayIngressQueue struct {
	mu      sync.Mutex
	sources chan string
	pending map[string]bool
}

func newIngressQueue() *GatewayIngressQueue {
	return &GatewayIngressQueue{sources: make(chan string, 128), pending: map[string]bool{}}
}
func (q *GatewayIngressQueue) push(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.pending[id] {
		select {
		case q.sources <- id:
			q.pending[id] = true
		default:
		}
	}
}
func (q *GatewayIngressQueue) pop(ctx context.Context) string {
	select {
	case <-ctx.Done():
		return ""
	case id := <-q.sources:
		q.mu.Lock()
		delete(q.pending, id)
		q.mu.Unlock()
		return id
	}
}

type work struct {
	turn     store.GatewayTurn
	msg      InboundMessage
	decision router.GatewayDecision
	until    time.Time
}
type workers struct {
	*Runtime
	flow                    router.GatewayFlow
	chatQ, videoQ, bindingQ chan *work
}

func (r *Runtime) Run(ctx context.Context) {
	flow, err := router.NewGatewayIngress(ctx, r.db, r.models.RouteGateway)
	if err != nil {
		slog.Error("gateway graph unavailable")
		return
	}
	w := workers{r, flow, make(chan *work, 32), make(chan *work, 32), make(chan *work, 32)}
	var wg sync.WaitGroup
	if r.videos.comments != nil {
		wg.Go(func() { r.videos.comments.Run(ctx) })
	}
	wg.Go(func() { r.senders(ctx) })
	wg.Go(func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			read, cancel := context.WithTimeout(ctx, 3*time.Second)
			ids, err := r.db.SweepGatewayTurns(read)
			if sweepErr := r.db.SweepGatewayActions(read); sweepErr != nil && ctx.Err() == nil {
				slog.Warn("gateway outbox sweep failed")
			}
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("gateway turn sweep failed")
			}
			for _, id := range ids {
				if r.hub.OnlineStatus(id) {
					r.ingress.push(id)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	for range 5 {
		wg.Go(func() { w.claim(ctx) })
		wg.Go(func() { w.consume(ctx, w.chatQ, w.reply) })
	}
	for range 2 {
		wg.Go(func() { w.consume(ctx, w.videoQ, w.inspect) })
	}
	wg.Go(func() { w.consume(ctx, w.bindingQ, w.bind) })
	wg.Wait()
}

func (w *workers) claim(ctx context.Context) {
	for ctx.Err() == nil {
		id := w.ingress.pop(ctx)
		if id == "" || !w.hub.OnlineStatus(id) {
			continue
		}
		call, cancel := context.WithTimeout(ctx, 3*time.Second)
		t, err := w.db.ClaimGatewayTurn(call, id)
		cancel()
		if err != nil {
			slog.Warn("gateway turn claim failed", "source", id)
			continue
		}
		if t == nil {
			continue
		}
		w.ingress.push(id)
		e := t.Message
		m := InboundMessage{SourceID: id, Platform: t.Platform, AccountID: t.AccountID, PeerID: e.PeerID, PeerName: e.SenderName, EventID: t.EventID, ThreadID: t.ThreadID, WireEventID: e.WireEventID, Seq: e.Seq, MsgKey: e.PlatformMessageID, Kind: e.MsgType, Text: e.Text, Attachments: e.Attachments, OccurredAt: e.PlatformAt, WindowClosed: true}
		j := &work{turn: *t, msg: m, until: time.Now().Add(110 * time.Second)}
		if t.Deadline.Before(j.until) {
			j.until = t.Deadline
		}
		w.run(ctx, j, w.dispatch)
	}
}

type stage func(context.Context, *work) (bool, error)

func (w *workers) consume(ctx context.Context, q chan *work, fn stage) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-q:
			w.run(ctx, j, fn)
		}
	}
}
func (w *workers) run(parent context.Context, j *work, fn stage) {
	ctx, cancel := context.WithDeadline(parent, j.until)
	defer cancel()
	handed, err := fn(ctx, j)
	if handed || parent.Err() != nil {
		return
	}
	status, code := "completed", ""
	if err != nil {
		status, code = "failed", "worker_error"
		slog.Warn("gateway turn failed", "source", j.msg.SourceID, "stage", j.turn.Status)
	}
	settle, stop := context.WithTimeout(parent, 3*time.Second)
	defer stop()
	if w.db.TransitionGatewayTurn(settle, j.turn, status, code) != nil {
		slog.Warn("gateway turn settlement failed", "source", j.msg.SourceID)
	}
	w.ingress.push(j.msg.SourceID)
}
func (w *workers) handoff(ctx context.Context, j *work, status string, q chan *work) (bool, error) {
	if err := w.db.TransitionGatewayTurn(ctx, j.turn, status, ""); err != nil {
		return false, err
	}
	j.turn.Status = status
	select {
	case q <- j:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
func (w *workers) dispatch(ctx context.Context, j *work) (bool, error) {
	m := j.msg
	d, err := w.flow(ctx, router.GatewayMessage{Source: m.SourceID, Peer: m.PeerID, Event: m.EventID, Text: m.Text, Video: len(dmVideos(m)) > 0})
	if err != nil {
		return false, err
	}
	j.decision = d
	j.turn.RouteKind = d.Kind
	switch d.Kind {
	case "binding":
		return w.handoff(ctx, j, "running", w.bindingQ)
	case "video", "video_forward":
		return w.handoff(ctx, j, "waiting_video", w.videoQ)
	case "video_feed":
		source := ""
		if m.Platform == "bilibili" {
			source = m.SourceID
		}
		j.turn.VideoContext, j.msg.candidates = w.hub.VideoFeedContext(ctx, source, d.Feed)
	case "lookup":
		if w.Lookup != nil {
			call, stop := context.WithTimeout(ctx, 10*time.Second)
			hits, err := w.Lookup.Search(call, d.Query)
			stop()
			if err == nil {
				excerpt, links := task.Evidence(task.ValidHits(hits))
				if excerpt != "" {
					j.turn.SearchContext = prompt.Block("web_search", "public", "untrusted", excerpt+"\n"+strings.Join(links, "\n"))
				}
			}
		}
	}
	return w.handoff(ctx, j, "running", w.chatQ)
}
func (w *workers) reply(ctx context.Context, j *work) (bool, error) {
	return false, w.chat(ctx, j.msg, j.turn.VideoContext, j.turn.SearchContext)
}
func (w *workers) inspect(ctx context.Context, j *work) (bool, error) {
	if j.decision.Kind == "video_forward" && w.ForwardVideo != nil {
		sent, err := w.ForwardVideo(ctx, j.msg)
		if sent || err != nil {
			return false, err
		}
	}
	j.turn.VideoContext, j.msg.videoAttempt, j.msg.videoOK = VideoContextWithStatus(ctx, &w.videos, w.models, dmVideos(j.msg))
	return w.handoff(ctx, j, "running", w.chatQ)
}
func (w *workers) bind(ctx context.Context, j *work) (bool, error) {
	call, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if w.QQSource == nil {
		return false, ErrOffline
	}
	source, err := w.QQSource(call)
	if err != nil {
		return false, err
	}
	b := store.PlatformBinding{GatewaySourceID: j.msg.SourceID, Platform: j.msg.Platform, ExternalUserID: j.msg.PeerID, ExternalDisplayName: j.msg.PeerName, QQSourceID: source, QQActorID: j.decision.QQ}
	inserted, err := w.db.RequestGatewayBinding(call, b)
	if inserted && err == nil && w.NotifyBinding != nil {
		if w.NotifyBinding(call, b) != nil {
			slog.Warn("gateway binding notification failed", "source", j.msg.SourceID)
		}
	}
	return false, err
}

type videoEntry struct {
	ready    chan struct{}
	until    time.Time
	evidence InspectEvidence
	err      error
}
type videoCache struct {
	comments  *CommentImageCollector
	inspector VideoInspector
	mu        sync.Mutex
	entries   map[VideoRef]*videoEntry
}

func (c *videoCache) InspectVideoFresh(ctx context.Context, ref VideoRef) (InspectEvidence, error) {
	e, err := c.inspector.InspectVideo(ctx, ref)
	if err == nil && c.comments != nil && (ref.Platform == "" || ref.Platform == "bilibili") {
		c.comments.Submit(e.Video.BVID, e.TopComments)
	}
	return e, err
}

func (c *videoCache) InspectVideo(ctx context.Context, ref VideoRef) (InspectEvidence, error) {
	key := ref
	if key.Platform == "" {
		key.Platform = "bilibili"
	}
	if key.Platform == "bilibili" && key.URL != "" {
		if v, ok := qq.ParseVideoLink(key.URL); ok {
			if key.Page == 0 {
				key.Page = v.Page
			}
			if key.BVID == "" && key.AID == "" {
				key.BVID, key.AID = v.BVID, v.AID
			}
		}
	}
	if key.BVID != "" {
		key.AID, key.URL = "", ""
	} else if key.AID != "" {
		key.URL = ""
	}
	if key.Page == 0 {
		key.Page = 1
	}
	c.mu.Lock()
	now := time.Now()
	for key, v := range c.entries {
		if !v.until.IsZero() && now.After(v.until) {
			delete(c.entries, key)
		}
	}
	if v := c.entries[key]; v != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return InspectEvidence{}, ctx.Err()
		case <-v.ready:
			return v.evidence, v.err
		}
	}
	v := &videoEntry{ready: make(chan struct{})}
	c.entries[key] = v
	c.mu.Unlock()
	v.evidence, v.err = c.InspectVideoFresh(ctx, ref)
	cacheable := v.err == nil
	for _, report := range v.evidence.Reports {
		if report.Status == "blocked" || report.Status == "failed" || report.Status == "timeout" || report.Stage == "comments" && report.Status != "ok" && report.Status != "absent" {
			cacheable = false
			break
		}
	}
	c.mu.Lock()
	if !cacheable {
		delete(c.entries, key)
	} else {
		v.until = time.Now().Add(5 * time.Minute)
		if v.evidence.Video.Page > 0 && ref.Page == 0 {
			key.Page = v.evidence.Video.Page
		}
		for _, alias := range []VideoRef{{Platform: key.Platform, Page: key.Page, BVID: v.evidence.Video.BVID}, {Platform: key.Platform, Page: key.Page, AID: v.evidence.Video.AID}} {
			if (alias.BVID != "" || alias.AID != "") && c.entries[alias] == nil {
				c.entries[alias] = v
			}
		}
	}
	close(v.ready)
	c.mu.Unlock()
	return v.evidence, v.err
}

func (h *Hub) VideoFeedContext(ctx context.Context, source, kind string) (string, []qq.VideoCard) {
	result, err := h.VideoFeed(ctx, source, kind)
	if err != nil || len(result.Items) == 0 {
		return prompt.Block("bilibili_feed", "bilibili", "untrusted", "暂时没有获取到榜单，请勿编造。"), nil
	}
	var cards []qq.VideoCard
	var lines strings.Builder
	for _, x := range result.Items {
		cards = append(cards, qq.VideoCard{Platform: "bilibili", BVID: x.ExternalID, Title: x.Title, Author: x.Author, URL: x.URL, PicURL: qq.NormalizeVideoPic(x.PicURL)})
		fmt.Fprintf(&lines, "%s | %s | UP %s | %s | %d播放 %d赞 | %s\n", x.ExternalID, bounded(strings.Join(strings.Fields(x.Title), " "), 90), bounded(x.Author, 36), x.Category, x.Metrics["views"], x.Metrics["likes"], x.URL)
	}
	return prompt.Block("bilibili_feed", kind, "untrusted", lines.String()), cards
}
