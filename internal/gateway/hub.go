package gateway

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

var (
	ErrOffline     = errors.New("gateway offline")
	ErrUnsupported = errors.New("unsupported or ungranted capability")
	ErrConflict    = errors.New("another store is connected")
)

func IntersectCapabilities(advertised, granted []string) []string {
	result := []string{}
	for _, c := range advertised {
		if slices.Contains(granted, c) && !slices.Contains(result, c) {
			result = append(result, c)
		}
	}
	return result
}

type entry struct {
	session PlatformSession
	online  bool
}

type Hub struct {
	Store Store
	feeds map[[2]string]*feedEntry
	// Set hooks before serving. Hooks should enqueue work and return promptly.
	OnInboundReady func(InboundMessage)
	onOnline       func()
	OnAlert        func(PlatformAlert)
	mu             sync.RWMutex
	sessions       map[string]entry
	alerts         map[[3]string]alertRecord
}

type alertRecord struct {
	state string
	at    time.Time
}

func NewHub(db Store) *Hub {
	return &Hub{Store: db, feeds: make(map[[2]string]*feedEntry), sessions: make(map[string]entry), alerts: make(map[[3]string]alertRecord)}
}

// Reserve before upgrade to catch conflicting stores even during restore.
func (h *Hub) Reserve(s PlatformSession) error {
	h.mu.Lock()
	old := h.sessions[s.SourceID()].session
	if old != nil && old.StoreID() != s.StoreID() {
		h.mu.Unlock()
		return ErrConflict
	}
	h.sessions[s.SourceID()] = entry{session: s}
	if h.onOnline != nil {
		h.onOnline()
	}
	h.mu.Unlock()
	if old != nil && old != s {
		old.Close("reconnected")
	}
	return nil
}

func (h *Hub) Activate(s PlatformSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions[s.SourceID()].session != s {
		return false
	}
	h.sessions[s.SourceID()] = entry{s, true}
	if h.onOnline != nil {
		h.onOnline()
	}
	return true
}

func (h *Hub) Release(s PlatformSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions[s.SourceID()].session != s {
		return false
	}
	delete(h.sessions, s.SourceID())
	if h.onOnline != nil {
		h.onOnline()
	}
	return true
}

func (h *Hub) Disconnect(id, reason string) error {
	h.mu.Lock()
	s := h.sessions[id].session
	if s != nil {
		h.sessions[id] = entry{session: s}
		if h.onOnline != nil {
			h.onOnline()
		}
	}
	h.mu.Unlock()
	if s != nil {
		return s.Close(reason)
	}
	return nil
}

// Sera negotiates grants only during welcome. Reconnect to renegotiate both directions.
func (h *Hub) RefreshGrants(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := h.Store.GetGatewayPlatformBySourceID(ctx, id)
	if err != nil {
		return err
	}
	h.mu.RLock()
	e := h.sessions[id]
	h.mu.RUnlock()
	if e.session != nil && (!e.online || !p.Enabled || !slices.Equal(e.session.EffectiveCapabilities(), IntersectCapabilities(p.AdvertisedCapabilities, p.GrantedCapabilities))) {
		return h.Disconnect(id, "grants changed")
	}
	return nil
}

func (h *Hub) Session(id string) PlatformSession {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if e := h.sessions[id]; e.online {
		return e.session
	}
	return nil
}

func (h *Hub) OnlineStatus(id string) bool { return h.Session(id) != nil }
func (h *Hub) FindOnlineByPlatformAndCapability(platform, capability string) PlatformSession {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, e := range h.sessions {
		if e.online && e.session.Platform() == platform && e.session.HasCapability(capability) {
			return e.session
		}
	}
	return nil
}

func (h *Hub) Alert(a PlatformAlert) {
	if h.OnAlert == nil {
		return
	}
	key := [3]string{a.SourceID, a.Scope, a.PeerID}
	h.mu.Lock()
	last := h.alerts[key]
	if last.state == a.Current && time.Since(last.at) < time.Minute {
		h.mu.Unlock()
		return
	}
	for k, v := range h.alerts {
		if time.Since(v.at) >= time.Minute {
			delete(h.alerts, k)
		}
	}
	h.alerts[key] = alertRecord{a.Current, time.Now()}
	h.mu.Unlock()
	h.OnAlert(a)
}

func (h *Hub) InspectVideo(ctx context.Context, r VideoRef) (InspectEvidence, error) {
	if r.Platform == "" {
		r.Platform = "bilibili"
	}
	for _, c := range []string{"video.inspect", "content.inspect"} {
		if s := h.FindOnlineByPlatformAndCapability(r.Platform, c); s != nil {
			ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			return s.InspectVideo(ctx, r, time.Until(deadline))
		}
	}
	return InspectEvidence{}, ErrOffline
}

func (h *Hub) BrowseFeed(ctx context.Context, id string, r BrowseRequest) (BrowseResult, error) {
	s := h.Session(id)
	if s == nil {
		return BrowseResult{}, ErrOffline
	}
	if s.Protocol() == "bilicat.v1" {
		if r.Feed == "" {
			r.Feed = "recommend"
			if !s.HasCapability("video.recommend") {
				r.Feed = "popular"
			}
		}
		return h.VideoFeed(ctx, id, r.Feed)
	}
	if !s.HasCapability("content.browse") && !s.HasCapability("browse_feed") {
		return BrowseResult{}, ErrUnsupported
	}
	return s.BrowseFeed(ctx, r)
}

func (h *Hub) SendDM(ctx context.Context, id string, r OutboundRequest) (OutboundResult, error) {
	s := h.Session(id)
	if s == nil {
		return OutboundResult{Outcome: "not_sent"}, ErrOffline
	}
	capability := "dm.text"
	if r.MediaRef != nil {
		if s.Protocol() != "bilicat.v1" {
			return OutboundResult{Outcome: "not_sent"}, ErrUnsupported
		}
		capability = "dm.video.native"
		if (r.MediaRef.BVID == "" && r.MediaRef.AID == "" || r.MediaRef.Page > 1) && s.HasCapability("dm.text") {
			// SendVideoRef only accepts a BV or av ID. Text preserves short URLs and pages.
			capability = "dm.text"
			r.Text = BilibiliShareMessage(*r.MediaRef, "", r.Text)
			r.MediaRef = nil
		} else if s.HasCapability("dm.video") {
			capability = "dm.video"
		} else if !s.HasCapability(capability) && s.HasCapability("dm.text") {
			capability = "dm.text"
			ref := *r.MediaRef
			var title string
			if s.HasCapability("video.inspect") {
				inspect, cancel := context.WithTimeout(ctx, 3*time.Second)
				ev, err := s.InspectVideo(inspect, ref, 3*time.Second)
				cancel()
				if err == nil {
					title = ev.Video.Title
					ref = ResolvedVideo(ref, ev.Video)
				}
			}
			r.Text = BilibiliShareMessage(ref, title, r.Text)
			r.MediaRef = nil
		}
	}
	if s.Protocol() == "bilicat.v1" && !s.HasCapability(capability) || s.Protocol() == "channel.v1" && !s.HasCapability("im.send_text") {
		return OutboundResult{ActionID: r.ActionID, Outcome: "not_sent"}, ErrUnsupported
	}
	return s.SendDM(ctx, r)
}

func (h *Hub) GetDelivery(ctx context.Context, id, action, key string) (OutboundResult, error) {
	s := h.Session(id)
	if s == nil {
		return OutboundResult{Outcome: "unknown"}, ErrOffline
	}
	if s.Protocol() == "bilicat.v1" && !s.HasCapability("dm.delivery") {
		return OutboundResult{ActionID: action, Outcome: "unknown"}, ErrUnsupported
	}
	return s.GetDelivery(ctx, action, key)
}

func (h *Hub) ResetCircuit(ctx context.Context, id, bucket string, rev int64) error {
	s := h.Session(id)
	if s == nil {
		return ErrOffline
	}
	if !s.HasCapability("admin.reset") && !(s.Protocol() == "channel.v1" && s.HasCapability("admin.reset_circuit")) {
		return ErrUnsupported
	}
	return s.ResetCircuit(ctx, bucket, rev)
}

type feedEntry struct {
	done    chan struct{}
	expires time.Time
	result  BrowseResult
	err     error
}

// VideoFeed shares the first page between chat and scheduled browsing.
// An empty source selects an online Bilibili account for QQ.
func (h *Hub) VideoFeed(ctx context.Context, id, kind string) (BrowseResult, error) {
	if kind != "popular" && kind != "recommend" {
		return BrowseResult{}, ErrUnsupported
	}
	cap := "video." + kind
	s := h.Session(id)
	if id == "" {
		s = h.FindOnlineByPlatformAndCapability("bilibili", cap)
	}
	if s == nil {
		return BrowseResult{}, ErrOffline
	}
	if s.Protocol() != "bilicat.v1" || !s.HasCapability(cap) {
		return BrowseResult{}, ErrUnsupported
	}
	key := [2]string{s.SourceID(), kind}
	h.mu.Lock()
	if e := h.feeds[key]; e != nil && (e.expires.IsZero() || time.Now().Before(e.expires)) {
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return BrowseResult{}, ctx.Err()
		case <-e.done:
			return e.result, e.err
		}
	}
	e := &feedEntry{done: make(chan struct{})}
	h.feeds[key] = e
	h.mu.Unlock()
	e.result, e.err = s.BrowseFeed(ctx, BrowseRequest{Feed: kind})
	h.mu.Lock()
	if e.err != nil {
		delete(h.feeds, key)
	} else {
		e.expires = time.Now().Add(5 * time.Minute)
	}
	close(e.done)
	h.mu.Unlock()
	return e.result, e.err
}
