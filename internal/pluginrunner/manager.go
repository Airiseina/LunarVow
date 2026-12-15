package pluginrunner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type State struct {
	BotBaseURL      string     `json:"bot_base_url,omitempty"`
	PluginToken     string     `json:"plugin_token,omitempty"`
	PluginID        string     `json:"plugin_id"`
	Version         string     `json:"version"`
	PreviousVersion string     `json:"previous_version"`
	DesiredState    string     `json:"desired_state"`
	Entrypoint      Entrypoint `json:"entrypoint"`
	BearerToken     string     `json:"bearer_token"`
}
type process struct {
	op        sync.Mutex
	mu        sync.Mutex
	state     State
	committed State
	status    string
	port      int
	restarts  int
	lastError string
	cancel    context.CancelFunc
	done      chan struct{}
	logs      logRing
}
type Manager struct {
	mu         sync.Mutex
	disk       sync.Mutex
	plugins    map[string]*process
	dir, token string
	client     *http.Client
	ctx        context.Context
	cancel     context.CancelFunc
	// Test clock for restart backoff; production uses real seconds.
	backoff      time.Duration
	readyTimeout time.Duration
}

func New(dir, token string) (*Manager, error) {
	if token == "" {
		return nil, errors.New("LUNARVOW_PLUGIN_RUNNER_TOKEN is required")
	}
	abs, e := filepath.Abs(dir)
	if e != nil {
		return nil, e
	}
	if e = os.MkdirAll(abs, 0700); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{plugins: map[string]*process{}, dir: abs, token: token, ctx: ctx, cancel: cancel, client: &http.Client{Timeout: 70 * time.Second}, backoff: time.Second, readyTimeout: 10 * time.Second}
	raw, e := os.ReadFile(filepath.Join(abs, "state.json"))
	if os.IsNotExist(e) {
		return m, nil
	}
	if e != nil {
		cancel()
		return nil, e
	}
	var states []State
	if e = json.Unmarshal(raw, &states); e != nil {
		cancel()
		return nil, errors.New("invalid runner state")
	}
	for _, s := range states {
		if !validComponent(s.PluginID) || !validComponent(s.Version) || (s.PreviousVersion != "" && !validComponent(s.PreviousVersion)) {
			cancel()
			return nil, errors.New("invalid persisted plugin path")
		}
		if _, e = contained(abs, s.Entrypoint.Binary); e != nil {
			cancel()
			return nil, e
		}
		m.plugins[s.PluginID] = &process{state: s, committed: s, status: "stopped", logs: logRing{secrets: []string{token, s.BearerToken, s.PluginToken}}}
	}
	return m, nil
}
func (m *Manager) get(id string, create bool) (*process, error) {
	if !validComponent(id) {
		return nil, errors.New("invalid plugin ID")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.plugins[id]
	if p == nil && create {
		p = &process{state: State{PluginID: id}, status: "stopped", logs: logRing{secrets: []string{m.token}}}
		m.plugins[id] = p
	}
	if p == nil {
		return nil, os.ErrNotExist
	}
	return p, nil
}
func (m *Manager) all() []*process {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*process, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, p)
	}
	return out
}
func (m *Manager) save(target *process) error {
	m.disk.Lock()
	defer m.disk.Unlock()
	states := []State{}
	var next State
	for _, p := range m.all() {
		p.mu.Lock()
		s := p.committed
		if p == target {
			s = p.state
			next = s
		}
		p.mu.Unlock()
		if s.Version != "" {
			states = append(states, s)
		}
	}
	raw, e := json.MarshalIndent(states, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(m.dir, ".state-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(raw)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), filepath.Join(m.dir, "state.json")); e != nil {
		return e
	}
	target.mu.Lock()
	target.committed = next
	target.mu.Unlock()
	return nil
}
func (m *Manager) Install(ctx context.Context, id string, in InstallRequest) (InstallResult, error) {
	p, e := m.get(id, true)
	if e != nil {
		return InstallResult{}, e
	}
	p.op.Lock()
	defer p.op.Unlock()
	work, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	stopOnShutdown := context.AfterFunc(m.ctx, cancel)
	defer stopOnShutdown()
	stagedDir, e := m.stage(work, id, in)
	if e != nil {
		return InstallResult{}, e
	}
	defer os.RemoveAll(stagedDir)
	if e = os.MkdirAll(filepath.Join(m.dir, id, "data"), 0700); e != nil {
		return InstallResult{}, e
	}
	p.mu.Lock()
	old := p.state
	p.mu.Unlock()
	s := State{PluginID: id, Version: in.Version, PreviousVersion: old.Version, DesiredState: "running", Entrypoint: in.Entrypoint, BearerToken: old.BearerToken, BotBaseURL: in.BotBaseURL, PluginToken: in.PluginToken}
	if s.BotBaseURL == "" && s.PluginToken == "" {
		s.BotBaseURL, s.PluginToken = old.BotBaseURL, old.PluginToken
	}
	if old.Version == in.Version {
		s.PreviousVersion = old.PreviousVersion
	}
	if s.BearerToken == "" {
		var b [32]byte
		if _, e = rand.Read(b[:]); e != nil {
			return InstallResult{}, e
		}
		s.BearerToken = hex.EncodeToString(b[:])
	}
	releases := filepath.Join(m.dir, id, "releases")
	dest := filepath.Join(releases, in.Version)
	backup := ""
	if _, statErr := os.Stat(dest); statErr == nil {
		backup, e = os.MkdirTemp(releases, ".rollback-")
		if e != nil {
			return InstallResult{}, e
		}
		if e = os.Remove(backup); e != nil {
			return InstallResult{}, e
		}
	} else if !os.IsNotExist(statErr) {
		return InstallResult{}, statErr
	}
	// Never replace a directory while the previous process is using it.
	m.stopProcess(p)
	backedUp, promoted := false, false
	if backup != "" {
		e = os.Rename(dest, backup)
		backedUp = e == nil
	}
	if e == nil {
		e = os.Rename(stagedDir, dest)
		promoted = e == nil
	}
	if e == nil {
		p.mu.Lock()
		p.state = s
		p.restarts = 0
		p.mu.Unlock()
		p.logs.mu.Lock()
		p.logs.secrets = append(p.logs.secrets, m.token, s.BearerToken, s.PluginToken)
		p.logs.mu.Unlock()
		if e = m.startProcess(work, p); e == nil {
			e = m.save(p)
		}
	}
	if e != nil {
		m.stopProcess(p)
		if promoted {
			e = errors.Join(e, os.RemoveAll(dest))
		}
		if backedUp {
			if old.Version == in.Version || !promoted {
				e = errors.Join(e, os.Rename(backup, dest))
			} else {
				e = errors.Join(e, os.RemoveAll(backup))
			}
		}
		p.mu.Lock()
		p.state = old
		p.mu.Unlock()
		if old.Version != "" && old.DesiredState == "running" {
			rollback, stop := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
			re := m.startProcess(rollback, p)
			stop()
			if re != nil {
				_ = m.save(p)
				return InstallResult{}, fmt.Errorf("install failed; rollback failed: %w", errors.Join(e, re))
			}
		}
		_ = m.save(p)
		return InstallResult{}, fmt.Errorf("install failed; previous release restored: %w", e)
	}
	if backedUp {
		_ = os.RemoveAll(backup)
	}
	return m.result(p), nil
}
func (m *Manager) result(p *process) InstallResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	return InstallResult{PluginID: p.state.PluginID, Version: p.state.Version, EndpointURL: "/p/" + p.state.PluginID, BearerToken: p.state.BearerToken, Status: p.status}
}
func (m *Manager) Start(ctx context.Context, id string) (InstallResult, error) {
	p, e := m.get(id, false)
	if e != nil {
		return InstallResult{}, e
	}
	p.op.Lock()
	defer p.op.Unlock()
	p.mu.Lock()
	p.state.DesiredState = "running"
	p.mu.Unlock()
	if e = m.save(p); e != nil {
		return InstallResult{}, e
	}
	e = m.startProcess(ctx, p)
	return m.result(p), e
}
func (m *Manager) Stop(id string) error {
	p, e := m.get(id, false)
	if e != nil {
		return e
	}
	p.op.Lock()
	defer p.op.Unlock()
	p.mu.Lock()
	p.state.DesiredState = "stopped"
	p.mu.Unlock()
	if e = m.save(p); e != nil {
		return e
	}
	m.stopProcess(p)
	return nil
}
func (m *Manager) Delete(id string, purge bool) error {
	p, e := m.get(id, false)
	if e != nil {
		return e
	}
	p.op.Lock()
	defer p.op.Unlock()
	m.stopProcess(p)
	// Keep the object in the map: concurrent requests holding it remain serialized.
	p.mu.Lock()
	old := p.state
	p.state = State{PluginID: id}
	p.mu.Unlock()
	if e = m.save(p); e != nil {
		p.mu.Lock()
		p.state = old
		p.mu.Unlock()
		return e
	}
	root := filepath.Join(m.dir, id)
	if purge {
		return os.RemoveAll(root)
	}
	return os.RemoveAll(filepath.Join(root, "releases"))
}
func (m *Manager) Restore(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range m.all() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.op.Lock()
			defer p.op.Unlock()
			p.mu.Lock()
			run := p.state.DesiredState == "running"
			p.mu.Unlock()
			if run {
				_ = m.startProcess(ctx, p)
			}
		}()
	}
	wg.Wait()
}
func (m *Manager) Close() {
	m.cancel()
	var wg sync.WaitGroup
	for _, p := range m.all() {
		wg.Add(1)
		go func() { defer wg.Done(); p.op.Lock(); defer p.op.Unlock(); m.stopProcess(p) }()
	}
	wg.Wait()
}
func (m *Manager) stopProcess(p *process) {
	p.mu.Lock()
	cancel, done := p.cancel, p.done
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	p.mu.Lock()
	p.cancel = nil
	p.done = nil
	p.port = 0
	p.status = "stopped"
	p.mu.Unlock()
}
func (m *Manager) startProcess(ctx context.Context, p *process) error {
	p.mu.Lock()
	if p.status == "running" {
		p.mu.Unlock()
		return nil
	}
	previousCancel, previousDone := p.cancel, p.done
	p.mu.Unlock()
	if previousCancel != nil {
		previousCancel()
		<-previousDone
	}
	p.mu.Lock()
	if p.state.Version == "" {
		p.mu.Unlock()
		return os.ErrNotExist
	}
	run, cancel := context.WithCancel(m.ctx)
	done := make(chan struct{})
	p.cancel = cancel
	p.done = done
	p.status = "starting"
	s := p.state
	p.mu.Unlock()
	p.logs.mu.Lock()
	p.logs.secrets = append(p.logs.secrets, s.PluginToken)
	p.logs.mu.Unlock()
	ready := make(chan error, 1)
	go m.supervise(run, p, s, ready, done)
	select {
	case e := <-ready:
		return e
	case <-ctx.Done():
		cancel()
		<-done
		return ctx.Err()
	}
}
func (m *Manager) supervise(ctx context.Context, p *process, s State, ready chan<- error, done chan struct{}) {
	defer close(done)
	first := true
	var crashes []time.Time
	for ctx.Err() == nil {
		cmd, exit, port, e := m.launch(ctx, p, s)
		if e == nil {
			e = m.probe(ctx, s.BearerToken, port, exit)
		}
		if e != nil {
			if cmd != nil {
				_ = cmd.Process.Kill()
				<-exit
			}
			if first {
				p.mu.Lock()
				p.status = "crashed"
				p.lastError = "process failed readiness"
				p.mu.Unlock()
				ready <- errors.New("plugin failed /manifest readiness")
				return
			}
		} else {
			p.mu.Lock()
			p.status = "running"
			p.port = port
			p.lastError = ""
			p.mu.Unlock()
			if first {
				ready <- nil
				first = false
			}
			<-exit
		}
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		recent := crashes[:0]
		for _, t := range crashes {
			if now.Sub(t) < 10*time.Minute {
				recent = append(recent, t)
			}
		}
		crashes = append(recent, now)
		p.mu.Lock()
		p.port = 0
		p.status = "restarting"
		p.lastError = "process exited unexpectedly"
		p.restarts++
		if len(crashes) >= 5 {
			p.status = "crashed"
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		delay := m.backoff * time.Duration(1<<min(len(crashes)-1, 4))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	if first {
		ready <- context.Canceled
	}
}
func (m *Manager) launch(ctx context.Context, p *process, s State) (*exec.Cmd, <-chan error, int, error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, nil, 0, e
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	root := filepath.Join(m.dir, s.PluginID, "releases", s.Version)
	binary, e := contained(root, s.Entrypoint.Binary)
	if e != nil {
		return nil, nil, 0, e
	}
	args := make([]string, len(s.Entrypoint.Args))
	for i, a := range s.Entrypoint.Args {
		args[i] = strings.ReplaceAll(a, "{data_dir}", filepath.Join(m.dir, s.PluginID, "data"))
	}
	cmd := exec.Command(binary, args...)
	cmd.Dir = root
	// Do not inherit Runner's control token, bot secrets, or unrelated host keys.
	env := map[string]string{}
	for _, key := range []string{"PATH", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TZ", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v := os.Getenv(key); v != "" {
			env[key] = v
		}
	}
	for k, v := range s.Entrypoint.Env {
		env[k] = v
	}
	if s.BotBaseURL != "" && s.PluginToken != "" {
		env["LUNARVOW_BASE_URL"] = s.BotBaseURL
		env["LUNARVOW_PLUGIN_ID"] = s.PluginID
		env["LUNARVOW_PLUGIN_TOKEN"] = s.PluginToken
	}
	for k, v := range map[string]string{"DATA_DIR": filepath.Join(m.dir, s.PluginID, "data"), "PLUGIN_DATA_DIR": filepath.Join(m.dir, s.PluginID, "data"), "PLUGIN_MODE": "http", "PLUGIN_AUTO_SCHEDULE": "false", "PLUGIN_SERVER_HOST": "127.0.0.1", "PLUGIN_SERVER_PORT": strconv.Itoa(port), "PLUGIN_SERVER_BEARER_TOKEN": s.BearerToken, "HOST": "127.0.0.1", "PORT": strconv.Itoa(port), "BEARER_TOKEN": s.BearerToken} {
		env[k] = v
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdout, stderr := &logStream{ring: &p.logs}, &logStream{ring: &p.logs}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if e = cmd.Start(); e != nil {
		return nil, nil, 0, e
	}
	exit := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		e := cmd.Wait()
		stdout.flush()
		stderr.flush()
		exit <- e
		close(exit)
		close(finished)
	}()
	go func() {
		select {
		case <-finished:
			return
		case <-ctx.Done():
		}
		terminate(cmd.Process)
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		select {
		case <-finished:
		case <-timer.C:
			_ = cmd.Process.Kill()
		}
	}()
	return cmd, exit, port, nil
}
func (m *Manager) probe(ctx context.Context, token string, port int, exit <-chan error) error {
	work, cancel := context.WithTimeout(ctx, m.readyTimeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, _ := http.NewRequestWithContext(work, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/manifest", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, e := m.client.Do(req)
		if e == nil {
			_ = res.Body.Close()
			if res.StatusCode == 200 {
				return nil
			}
		}
		select {
		case <-work.Done():
			return work.Err()
		case <-exit:
			return errors.New("process exited before readiness")
		case <-ticker.C:
		}
	}
}
