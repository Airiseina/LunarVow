package pluginrunner

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type PluginStatus struct {
	PluginID string `json:"plugin_id"`
	Version  string `json:"version"`
	Status   string `json:"status"`
}
type Health struct {
	OK       bool           `json:"ok"`
	OS       string         `json:"os"`
	Arch     string         `json:"arch"`
	Platform string         `json:"platform"`
	Plugins  []PluginStatus `json:"plugins"`
}
type Logs struct {
	Status    string   `json:"status"`
	Restarts  int      `json:"restarts"`
	LastError string   `json:"last_error"`
	Lines     []string `json:"lines"`
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/p/") {
		m.proxy(w, r)
		return
	}
	want := sha256.Sum256([]byte("Bearer " + m.token))
	got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
	if subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		reply(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method == "GET" && r.URL.Path == "/runner/v1/health" {
		h := Health{OK: true, OS: runtime.GOOS, Arch: runtime.GOARCH, Platform: runtime.GOOS + "/" + runtime.GOARCH, Plugins: []PluginStatus{}}
		for _, p := range m.all() {
			p.mu.Lock()
			if p.state.Version != "" {
				h.Plugins = append(h.Plugins, PluginStatus{p.state.PluginID, p.state.Version, p.status})
			}
			p.mu.Unlock()
		}
		reply(w, 200, h)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/runner/v1/plugins/")
	if path == r.URL.Path {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(path, "/")
	id := parts[0]
	var out any
	var e error
	switch {
	case len(parts) == 2 && parts[1] == "callback" && r.Method == "POST":
		var in CallbackRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in) != nil {
			reply(w, 400, map[string]string{"error": "invalid callback"})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		e = m.UpdateCallback(r.Context(), id, in)
		out = map[string]bool{"updated": e == nil}
	case len(parts) == 2 && parts[1] == "install" && r.Method == "POST":
		var in InstallRequest
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			reply(w, 400, map[string]string{"error": "invalid request"})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(90 * time.Second))
		out, e = m.Install(r.Context(), id, in)
	case len(parts) == 2 && parts[1] == "start" && r.Method == "POST":
		out, e = m.Start(r.Context(), id)
	case len(parts) == 2 && parts[1] == "stop" && r.Method == "POST":
		e = m.Stop(id)
		out = map[string]string{"status": "stopped"}
	case len(parts) == 1 && r.Method == "DELETE":
		e = m.Delete(id, r.URL.Query().Get("purge_data") == "true")
		out = map[string]string{"status": "deleted"}
	case len(parts) == 2 && parts[1] == "logs" && r.Method == "GET":
		var p *process
		p, e = m.get(id, false)
		if e == nil {
			p.mu.Lock()
			out = Logs{p.status, p.restarts, p.lastError, p.logs.snapshot()}
			p.mu.Unlock()
		}
	default:
		http.NotFound(w, r)
		return
	}
	if e != nil {
		code := 400
		if errors.Is(e, os.ErrNotExist) {
			code = 404
		}
		reply(w, code, map[string]string{"error": e.Error()})
		return
	}
	reply(w, 200, out)
}
func (m *Manager) proxy(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/p/"), "/", 2)
	p, e := m.get(parts[0], false)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	p.mu.Lock()
	port, ready := p.port, p.status == "running"
	p.mu.Unlock()
	if !ready {
		reply(w, 503, map[string]string{"error": "plugin is not running"})
		return
	}
	target, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(port))
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, e error) {
		reply(w, 502, map[string]string{"error": "plugin unavailable"})
	}
	copy := r.Clone(r.Context())
	u := *r.URL
	copy.URL = &u
	copy.URL.Path = "/"
	if len(parts) == 2 {
		copy.URL.Path += parts[1]
	}
	copy.URL.RawPath = ""
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	proxy.ServeHTTP(w, copy)
}
