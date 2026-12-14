// Package napcat implements OneBot 11 universal WebSocket sessions in either direction.
package napcat

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"lunarvow/internal/app"
	"lunarvow/internal/qq"
)

type Response struct {
	Wording string          `json:"wording"`
	Message string          `json:"message"`
	Echo    string          `json:"echo"`
	Status  string          `json:"status"`
	Retcode *int            `json:"retcode"`
	Data    json.RawMessage `json:"data"`
}

func (r Response) OK() bool { return r.Status == "ok" && r.Retcode != nil && *r.Retcode == 0 }

// Outcome never contains the platform's error message or raw response.
func (r Response) Outcome() (state, code, messageID string) {
	if r.OK() {
		var object map[string]json.RawMessage
		if json.Unmarshal(r.Data, &object) == nil && object != nil {
			for _, key := range []string{"message_id", "res_id"} {
				if id := responseReceipt(object[key]); id != "" {
					return "confirmed", "receipt", id
				}
			}
		} else if id := responseReceipt(r.Data); id != "" {
			return "confirmed", "receipt", id
		}
	}
	if r.Status == "failed" && r.Retcode != nil && *r.Retcode != 0 {
		return "not_sent", "platform_rejected", ""
	}
	return "unknown", "invalid_or_async_receipt", ""
}

type Handler func(context.Context, json.RawMessage) error
type LinkObserver func(context.Context, bool) error
type session struct {
	conn         *websocket.Conn
	ctx          context.Context
	pending      map[string]chan Response
	ready        bool
	friends      map[string]bool
	friendsUntil time.Time
	groups       map[string]groupMembers
}

type groupMember struct {
	ID       qq.ID  `json:"user_id"`
	Card     string `json:"card"`
	Nickname string `json:"nickname"`
}
type groupMembers struct {
	members []groupMember
	until   time.Time
}
type Client struct {
	URL, Token, Account string
	Timeout             time.Duration
	HTTP                *http.Client
	FriendDiscovery     bool
	reverse             chan *websocket.Conn
	mu                  sync.Mutex
	current             *session
	state               app.Check
}

func New(url, token, account string, timeout time.Duration, httpClient *http.Client) *Client {
	return &Client{URL: url, Token: token, Account: account, Timeout: timeout, HTTP: httpClient, state: app.Check{State: "connecting"}}
}

func NewReverse(token, account string, timeout time.Duration) *Client {
	c := New("", token, account, timeout, nil)
	c.reverse = make(chan *websocket.Conn)
	return c
}

// ServeHTTP hands one authenticated universal connection to Run. A reconnect
// cannot displace a live session or consume receipts belonging to its predecessor.
func (c *Client) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.reverse == nil || c.Token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+c.Token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	role := r.Header.Get("X-Client-Role")
	if r.Header.Get("X-Self-ID") != c.Account || (role != "" && !strings.EqualFold(role, "Universal")) {
		http.Error(w, "wrong OneBot account or role", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	select {
	case c.reverse <- conn:
	case <-r.Context().Done():
		conn.CloseNow()
	case <-time.After(c.Timeout):
		conn.CloseNow()
	}
}
func (c *Client) Probe(context.Context) app.Check { c.mu.Lock(); defer c.mu.Unlock(); return c.state }
func (c *Client) Ready() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current != nil && c.current.ready && c.current.ctx.Err() == nil
}
func (c *Client) setState(state, code string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = app.Check{State: state, Code: code}
}
func (c *Client) Run(ctx context.Context, handle Handler, observe LinkObserver) {
	defer c.setState("stopped", "")
	if c.reverse != nil {
		for {
			c.setState("connecting", "awaiting_reverse_websocket")
			select {
			case <-ctx.Done():
				return
			case conn := <-c.reverse:
				c.serveSession(ctx, conn, handle, observe)
			}
		}
	}
	backoff := time.Second
	for ctx.Err() == nil {
		connected := c.connect(ctx, handle, observe)
		if ctx.Err() != nil {
			break
		}
		if c.Probe(ctx).Code == "" {
			c.setState("unavailable", "websocket_disconnected")
		}
		// Bounded jitter prevents synchronized reconnect storms.
		var b [1]byte
		_, _ = rand.Read(b[:])
		delay := backoff/2 + time.Duration(b[0])*backoff/512
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		if connected {
			backoff = time.Second
		} else if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}
func (c *Client) connect(ctx context.Context, handle Handler, observe LinkObserver) (wasReady bool) {
	dialCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	conn, res, err := websocket.Dial(dialCtx, c.URL, &websocket.DialOptions{HTTPClient: c.HTTP, HTTPHeader: http.Header{"Authorization": []string{"Bearer " + c.Token}}})
	cancel()
	if res != nil && err != nil && res.Body != nil {
		res.Body.Close()
	}
	if err != nil {
		c.setState("unavailable", "websocket_connect_failed")
		return false
	}
	return c.serveSession(ctx, conn, handle, observe)
}

func (c *Client) serveSession(ctx context.Context, conn *websocket.Conn, handle Handler, observe LinkObserver) (wasReady bool) {
	sessionCtx, stop := context.WithCancel(ctx)
	s := &session{conn: conn, ctx: sessionCtx, pending: map[string]chan Response{}}
	conn.SetReadLimit(128 << 10)
	if c.FriendDiscovery {
		conn.SetReadLimit(4 << 20)
	}
	c.mu.Lock()
	c.current = s
	c.mu.Unlock()
	incoming := make(chan json.RawMessage, 128)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer stop()
		for {
			typ, raw, err := conn.Read(sessionCtx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText || !json.Valid(raw) {
				return
			}
			var header struct {
				Echo       string `json:"echo"`
				PostType   string `json:"post_type"`
				NoticeType string `json:"notice_type"`
				SubType    string `json:"sub_type"`
			}
			if json.Unmarshal(raw, &header) != nil {
				return
			}
			if header.Echo != "" && header.PostType == "" {
				var response Response
				if json.Unmarshal(raw, &response) != nil {
					return
				}
				c.mu.Lock()
				ch := s.pending[header.Echo]
				c.mu.Unlock()
				if ch != nil {
					select {
					case ch <- response:
					default:
					}
				}
				if !strings.HasPrefix(header.Echo, "action:") {
					continue
				}
			}
			poke := header.PostType == "notice" && header.NoticeType == "notify" && header.SubType == "poke"
			if header.PostType == "notice" && !poke || header.PostType != "message" && header.PostType != "message_sent" && !poke && header.Echo == "" {
				continue
			}
			select {
			case incoming <- raw:
			default:
				return
			} // overflow is an explicit connection gap
		}
	}()
	defer func() {
		stop()
		conn.CloseNow()
		<-readDone
		c.mu.Lock()
		if c.current == s {
			c.current = nil
		}
		c.mu.Unlock()
		gapCtx, gapCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer gapCancel()
		_ = observe(gapCtx, false)
	}()
	login, _, err := c.call(sessionCtx, s, "get_login_info", map[string]any{}, "", false)
	var info struct {
		ID qq.ID `json:"user_id"`
	}
	if err != nil || !login.OK() || json.Unmarshal(login.Data, &info) != nil || string(info.ID) != c.Account {
		c.setState("unavailable", "account_mismatch_or_login_failed")
		return false
	}
	if !c.online(sessionCtx, s) {
		c.setState("offline", "onebot_not_online")
		return false
	}
	if err := observe(sessionCtx, true); err != nil {
		c.setState("unavailable", "ledger_unavailable")
		return false
	}
	c.mu.Lock()
	s.ready = true
	c.state = app.Check{State: "online"}
	c.mu.Unlock()
	wasReady = true
	workDone := make(chan struct{})
	go func() {
		defer close(workDone)
		defer stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case raw := <-incoming:
				if err := handle(sessionCtx, raw); err != nil {
					return
				}
			}
		}
	}()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for sessionCtx.Err() == nil {
		select {
		case <-sessionCtx.Done():
		case <-ticker.C:
			pingCtx, pingCancel := context.WithTimeout(sessionCtx, 5*time.Second)
			err := conn.Ping(pingCtx)
			pingCancel()
			if err != nil || !c.online(sessionCtx, s) {
				stop()
			}
		}
	}
	stop()
	<-workDone
	return wasReady
}

// ReadInfo exposes capability queries without providing a send bypass.
func (c *Client) ReadInfo(ctx context.Context, action string) (Response, error) {
	if action != "get_version_info" && action != "can_send_image" && action != "get_friend_list" {
		return Response{}, fmt.Errorf("unsupported inspection")
	}
	c.mu.Lock()
	s := c.current
	ready := s != nil && s.ready
	c.mu.Unlock()
	if !ready {
		return Response{}, fmt.Errorf("onebot unavailable")
	}
	r, _, err := c.call(ctx, s, action, map[string]any{}, "", true)
	return r, err
}

// ImageURL resolves a received OneBot image identifier on the authenticated QQ session.
func (c *Client) ImageURL(ctx context.Context, file string) (string, error) {
	r, _, err := c.Send(ctx, "get_image", map[string]any{"file": file}, "")
	if err != nil || !r.OK() {
		return "", fmt.Errorf("onebot image unavailable")
	}
	var info struct{ URL string }
	if json.Unmarshal(r.Data, &info) != nil || info.URL == "" {
		return "", fmt.Errorf("no QQ image URL")
	}
	return info.URL, nil
}

func (c *Client) FriendIDs(ctx context.Context) ([]string, error) {
	result, err := c.ReadInfo(ctx, "get_friend_list")
	if err != nil || !result.OK() {
		return nil, fmt.Errorf("onebot friend list unavailable")
	}
	var entries []struct {
		ID qq.ID `json:"user_id"`
	}
	if json.Unmarshal(result.Data, &entries) != nil || entries == nil {
		return nil, fmt.Errorf("invalid onebot friend list")
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.ID.Positive() && string(entry.ID) != c.Account {
			ids = append(ids, string(entry.ID))
		}
	}
	return ids, nil
}

// GroupRoster uses a per-connection friend cache. A failed or stale lookup
// grants no personal credit. Full group membership is needed only for seeding.
func (c *Client) GroupRoster(ctx context.Context, group, actor string, seed bool) qq.GroupRoster {
	c.mu.Lock()
	s := c.current
	if s == nil || !s.ready {
		c.mu.Unlock()
		return qq.GroupRoster{}
	}
	friends, until := s.friends, s.friendsUntil
	c.mu.Unlock()
	if time.Now().After(until) {
		ids, err := c.FriendIDs(ctx)
		friends = nil
		until = time.Now().Add(30 * time.Second)
		if err == nil {
			friends = make(map[string]bool, len(ids))
			for _, id := range ids {
				friends[id] = true
			}
			until = time.Now().Add(5 * time.Minute)
		}
		c.mu.Lock()
		if c.current != s {
			c.mu.Unlock()
			return qq.GroupRoster{}
		}
		s.friends, s.friendsUntil = friends, until
		c.mu.Unlock()
	}
	roster := qq.GroupRoster{SenderIsFriend: friends[actor]}
	if !seed || friends == nil {
		return roster
	}
	members := c.groupMembers(ctx, s, group)
	if len(members) == 0 {
		return roster
	}
	seen := make(map[string]bool, len(members))
	for _, m := range members {
		id := string(m.ID)
		if !m.ID.Positive() || id == c.Account || seen[id] {
			continue
		}
		seen[id] = true
		roster.MemberCount++
		if friends[id] {
			roster.FriendMembers = append(roster.FriendMembers, id)
		}
	}
	return roster
}

func (c *Client) groupMembers(ctx context.Context, s *session, group string) []groupMember {
	c.mu.Lock()
	cached := s.groups[group]
	c.mu.Unlock()
	if time.Now().Before(cached.until) {
		return cached.members
	}
	result, _, err := c.call(ctx, s, "get_group_member_list", map[string]any{"group_id": json.Number(group)}, "", true)
	var members []groupMember
	if err != nil || !result.OK() || json.Unmarshal(result.Data, &members) != nil {
		return nil
	}
	c.mu.Lock()
	if s.groups == nil {
		s.groups = make(map[string]groupMembers)
	}
	s.groups[group] = groupMembers{members: members, until: time.Now().Add(5 * time.Minute)}
	c.mu.Unlock()
	return members
}

// GroupNames must be called before entering a store transaction.
func (c *Client) GroupNames(ctx context.Context, group string) map[string]string {
	c.mu.Lock()
	s := c.current
	ready := s != nil && s.ready
	c.mu.Unlock()
	if !ready || !qq.ID(group).Positive() {
		return nil
	}
	names := map[string]string{}
	for _, m := range c.groupMembers(ctx, s, group) {
		name := qq.CleanName(m.Card)
		if name == "" {
			name = qq.CleanName(m.Nickname)
		}
		if m.ID.Positive() && name != "" {
			names[string(m.ID)] = name
		}
	}
	return names
}

func (c *Client) online(ctx context.Context, s *session) bool {
	r, _, err := c.call(ctx, s, "get_status", map[string]any{}, "", false)
	var status struct {
		Online bool `json:"online"`
	}
	return err == nil && r.OK() && json.Unmarshal(r.Data, &status) == nil && status.Online
}

// Send distinguishes requests not submitted from possibly submitted requests.
// The caller must persist sending before calling Send; attempted sends never retry here.
func (c *Client) Send(ctx context.Context, action string, params map[string]any, echo string) (Response, bool, error) {
	c.mu.Lock()
	s := c.current
	ready := s != nil && s.ready
	c.mu.Unlock()
	if !ready {
		return Response{}, false, fmt.Errorf("onebot unavailable")
	}
	return c.call(ctx, s, action, params, echo, true)
}
func (c *Client) call(ctx context.Context, s *session, action string, params map[string]any, echo string, requireReady bool) (Response, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout(action))
	defer cancel()
	if echo == "" {
		echo = "probe:" + rand.Text()
	}
	raw, err := json.Marshal(struct {
		Action string         `json:"action"`
		Params map[string]any `json:"params"`
		Echo   string         `json:"echo"`
	}{action, params, echo})
	if err != nil {
		return Response{}, false, fmt.Errorf("invalid onebot request")
	}
	ch := make(chan Response, 1)
	c.mu.Lock()
	if c.current != s || s.ctx.Err() != nil || ctx.Err() != nil || requireReady && !s.ready {
		c.mu.Unlock()
		return Response{}, false, fmt.Errorf("onebot unavailable")
	}
	if _, exists := s.pending[echo]; exists {
		c.mu.Unlock()
		return Response{}, false, fmt.Errorf("duplicate request ID")
	}
	s.pending[echo] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(s.pending, echo); c.mu.Unlock() }()
	if err = s.conn.Write(ctx, websocket.MessageText, raw); err != nil {
		return Response{}, true, fmt.Errorf("onebot write uncertain")
	}
	select {
	case r := <-ch:
		return r, true, nil
	case <-ctx.Done():
		return Response{}, true, fmt.Errorf("onebot receipt timeout")
	case <-s.ctx.Done():
		return Response{}, true, fmt.Errorf("onebot disconnected")
	}
}

func responseReceipt(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		text = strings.TrimSpace(text)
		if text == "" {
			return ""
		}
		if n, err := strconv.ParseInt(text, 10, 64); err == nil && n == 0 {
			return ""
		}
		return text
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		if value := number.String(); value != "" && value != "0" && value != "-0" && !strings.ContainsAny(value, ".eE") {
			return value
		}
	}
	return ""
}
func (c *Client) requestTimeout(action string) time.Duration {
	switch action {
	case "send_private_forward_msg", "send_group_forward_msg":
		return 30 * time.Second
	case "set_qq_avatar", "send_qzone_msg", "comment_qzone", "get_qzone_feeds", "get_qzone_msg_list", "like_qzone", "set_qq_profile", "set_self_longnick", "set_qzone_profile", "set_diy_online_status":
		return max(c.Timeout, 30*time.Second)
	}
	return c.Timeout
}

// GetMessageSegments resolves a quoted OneBot message without downloading its media.
func (c *Client) GetMessageSegments(ctx context.Context, messageID string) ([]qq.Segment, error) {
	if !qq.ID(messageID).ValidMessage() {
		return nil, fmt.Errorf("invalid message ID")
	}
	resp, _, err := c.Send(ctx, "get_msg", map[string]any{"message_id": json.Number(messageID)}, "")
	if err != nil {
		return nil, err
	}
	if !resp.OK() {
		return nil, fmt.Errorf("get_msg rejected")
	}
	var data struct {
		Message json.RawMessage `json:"message"`
	}
	if err = json.Unmarshal(resp.Data, &data); err != nil {
		return nil, err
	}
	return qq.ParseSegments(data.Message)
}
