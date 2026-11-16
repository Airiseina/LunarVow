// Package onebot implements the OneBot 11 combined forward WebSocket transport.
package onebot

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"lunarvow/internal/app"
	"lunarvow/internal/qq"
)

type Response struct {
	Echo    string          `json:"echo"`
	Status  string          `json:"status"`
	Retcode *int            `json:"retcode"`
	Data    json.RawMessage `json:"data"`
}

func (r Response) OK() bool { return r.Status == "ok" && r.Retcode != nil && *r.Retcode == 0 }

// Outcome never contains the platform's error message or raw response.
func (r Response) Outcome() (state, code, messageID string) {
	if r.OK() {
		var d struct {
			ID qq.ID `json:"message_id"`
		}
		if json.Unmarshal(r.Data, &d) == nil && d.ID.ValidMessage() {
			return "confirmed", "receipt", string(d.ID)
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
	conn    *websocket.Conn
	ctx     context.Context
	pending map[string]chan Response
	ready   bool
}
type Client struct {
	URL, Token, Account string
	Timeout             time.Duration
	HTTP                *http.Client
	mu                  sync.Mutex
	current             *session
	state               app.Check
}

func New(url, token, account string, timeout time.Duration, httpClient *http.Client) *Client {
	return &Client{URL: url, Token: token, Account: account, Timeout: timeout, HTTP: httpClient, state: app.Check{State: "connecting"}}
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
	c.setState("stopped", "")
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
	sessionCtx, stop := context.WithCancel(ctx)
	s := &session{conn: conn, ctx: sessionCtx, pending: map[string]chan Response{}}
	conn.SetReadLimit(128 << 10)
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
				Echo     string `json:"echo"`
				PostType string `json:"post_type"`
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
			if header.PostType != "message" && header.PostType != "message_sent" && header.Echo == "" {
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
	if action != "get_version_info" && action != "can_send_image" {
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
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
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
