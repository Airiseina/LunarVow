package pluginrunner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunnerHelperProcess(t *testing.T) {
	if os.Getenv("RUNNER_TEST_HELPER") != "1" {
		return
	}
	if os.Getenv("PLUGIN_MODE") != "http" || os.Getenv("PLUGIN_AUTO_SCHEDULE") != "false" || os.Getenv("PLUGIN_SERVER_HOST") != "127.0.0.1" {
		os.Exit(4)
	}
	if os.Getenv("DATA_DIR") == "" || os.Getenv("DATA_DIR") != os.Getenv("PLUGIN_DATA_DIR") || os.Getenv("DATA_DIR") != os.Args[len(os.Args)-1] {
		os.Exit(5)
	}
	token := os.Getenv("PLUGIN_SERVER_BEARER_TOKEN")
	fmt.Println("Bearer " + token)
	fmt.Println(os.Getenv("LUNARVOW_PLUGIN_TOKEN"))
	fmt.Println("-----BEGIN PRIVATE KEY-----\nprivate-material\n-----END PRIVATE KEY-----")
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		if os.Getenv("FAIL_READY") == "1" {
			w.WriteHeader(503)
			return
		}
		if gate := os.Getenv("READY_FILE"); gate != "" {
			if _, err := os.Stat(gate); err != nil {
				w.WriteHeader(503)
				return
			}
		}
		w.Write([]byte(`{"plugin_id":"demo","version":"1.0.0"}`))
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Auth", r.Header.Get("Authorization"))
		w.Write([]byte(r.Method + ":" + r.URL.RawQuery))
	})
	mux.HandleFunc("/callback-env", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CallbackRequest{BotBaseURL: os.Getenv("LUNARVOW_BASE_URL"), PluginToken: os.Getenv("LUNARVOW_PLUGIN_TOKEN")})
	})
	mux.HandleFunc("/binary-tail", func(w http.ResponseWriter, r *http.Request) {
		path, err := os.Executable()
		if err != nil {
			w.WriteHeader(500)
			return
		}
		f, err := os.Open(path)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer f.Close()
		if _, err = f.Seek(-32, io.SeekEnd); err != nil {
			w.WriteHeader(500)
			return
		}
		_, _ = io.Copy(w, f)
	})
	if os.Getenv("CRASH") == "1" {
		time.AfterFunc(400*time.Millisecond, func() { os.Exit(8) })
	}
	err := http.ListenAndServe("127.0.0.1:"+os.Getenv("PLUGIN_SERVER_PORT"), mux)
	if err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}
func tarBytes(t *testing.T, headers []*tar.Header, contents [][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for i, h := range headers {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if i < len(contents) {
			if _, err := tw.Write(contents[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var helperOnce sync.Once
var helperArchive []byte

func helper(t *testing.T) []byte {
	t.Helper()
	helperOnce.Do(func() {
		path, e := os.Executable()
		if e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		helperArchive = tarBytes(t, []*tar.Header{{Name: "helper.exe", Mode: 0700, Size: int64(len(b))}}, [][]byte{b})
	})
	return helperArchive
}
func serveArtifact(t *testing.T, b []byte) (string, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(b) }))
	t.Cleanup(srv.Close)
	hash := sha256.Sum256(b)
	return srv.URL, hex.EncodeToString(hash[:])
}
func testManager(t *testing.T) *Manager {
	t.Helper()
	m, e := New(t.TempDir(), "control-test-secret")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(m.Close)
	return m
}
func requestFor(t *testing.T, env map[string]string) InstallRequest {
	t.Helper()
	endpoint, sum := serveArtifact(t, helper(t))
	if env == nil {
		env = map[string]string{}
	}
	env["RUNNER_TEST_HELPER"] = "1"
	env["GORACE"] = "atexit_sleep_ms=0"
	return InstallRequest{Version: "1.0.0", ArtifactURL: endpoint, SHA256: sum, Entrypoint: Entrypoint{Binary: "helper.exe", Args: []string{"-test.run=^TestRunnerHelperProcess$", "--", "{data_dir}"}, Env: env}}
}
func TestArchiveRejectsTraversalAndLinks(t *testing.T) {
	for _, name := range []string{"../escape", "foo/../../escape", "/absolute", "C:/absolute", `..\escape`} {
		t.Run(name, func(t *testing.T) {
			b := tarBytes(t, []*tar.Header{{Name: name, Mode: 0600, Size: 1}}, [][]byte{[]byte("x")})
			if e := extract(bytes.NewReader(b), t.TempDir(), 100); e == nil {
				t.Fatal("unsafe path accepted")
			}
		})
	}
	for _, kind := range []byte{tar.TypeSymlink, tar.TypeLink, tar.TypeFifo} {
		b := tarBytes(t, []*tar.Header{{Name: "link", Typeflag: kind, Linkname: "../outside"}}, nil)
		if e := extract(bytes.NewReader(b), t.TempDir(), 100); e == nil {
			t.Fatal("link accepted")
		}
	}
}
func TestInstallChecksumAndEntrypointLimits(t *testing.T) {
	m := testManager(t)
	b := tarBytes(t, []*tar.Header{{Name: "helper", Mode: 0600, Size: 1}}, [][]byte{[]byte("x")})
	endpoint, sum := serveArtifact(t, b)
	for _, in := range []InstallRequest{
		{Version: "1.0.0", ArtifactURL: endpoint, SHA256: strings.Repeat("0", 64)},
		{Version: "1.0.0", ArtifactURL: endpoint, SHA256: sum, MaxBytes: 2},
		{Version: "1.0.0", ArtifactURL: endpoint, SHA256: sum, Entrypoint: Entrypoint{Binary: "../outside"}},
		{Version: "../../outside", ArtifactURL: endpoint, SHA256: sum},
	} {
		if _, e := m.Install(t.Context(), "demo", in); e == nil {
			t.Fatal("invalid install accepted", in.Version)
		}
	}
	if _, e := os.Stat(filepath.Join(m.dir, "demo", "releases", "1.0.0")); !os.IsNotExist(e) {
		t.Fatal("invalid release was promoted")
	}
}
func TestLifecycleProxyRollbackAndRestore(t *testing.T) {
	m := testManager(t)
	in := requestFor(t, map[string]string{"PLUGIN_MODE": "pull", "PLUGIN_SERVER_PORT": "1", "BEARER_TOKEN": "override"})
	run, e := m.Install(t.Context(), "demo", in)
	if e != nil {
		t.Fatal(e)
	}
	if len(run.BearerToken) != 64 || run.Status != "running" {
		t.Fatal(run)
	}
	srv := httptest.NewServer(m)
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/p/demo/echo?foo=bar", nil)
	req.Header.Set("Authorization", "Bearer plugin-client")
	res, e := srv.Client().Do(req)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "POST:foo=bar" || res.Header.Get("X-Auth") != "Bearer plugin-client" {
		t.Fatal(string(b), res.Header)
	}
	data := filepath.Join(m.dir, "demo", "data", "persist")
	if e = os.WriteFile(data, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	bad := in
	bad.Version = "2.0.0"
	bad.Entrypoint = in.Entrypoint
	bad.Entrypoint.Env = map[string]string{"RUNNER_TEST_HELPER": "1", "FAIL_READY": "1", "GORACE": "atexit_sleep_ms=0"}
	m.readyTimeout = 300 * time.Millisecond
	if _, e = m.Install(t.Context(), "demo", bad); e == nil {
		t.Fatal("failed upgrade accepted")
	}
	if _, err := os.Stat(filepath.Join(m.dir, "demo", "releases", bad.Version)); !os.IsNotExist(err) {
		t.Fatal("failed release directory was retained", err)
	}
	p, _ := m.get("demo", false)
	if got := m.result(p); got.Version != "1.0.0" || got.Status != "running" || got.BearerToken != run.BearerToken {
		t.Fatal(got)
	}
	if b, e = os.ReadFile(data); e != nil || string(b) != "keep" {
		t.Fatal("business data lost", e)
	}
	m.Close()
	restored, e := New(m.dir, m.token)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	restored.Restore(t.Context())
	p, _ = restored.get("demo", false)
	if restored.result(p).Status != "running" {
		t.Fatal("desired running not restored")
	}
	if e = restored.Stop("demo"); e != nil {
		t.Fatal(e)
	}
	if e = restored.Delete("demo", false); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(data); e != nil {
		t.Fatal("uninstall removed data", e)
	}
}
func TestCrashFuseAndControlAuthentication(t *testing.T) {
	m := testManager(t)
	m.backoff = 5 * time.Millisecond
	if _, e := m.Install(t.Context(), "demo", requestFor(t, map[string]string{"CRASH": "1"})); e != nil {
		t.Fatal(e)
	}
	p, _ := m.get("demo", false)
	deadline := time.Now().Add(12 * time.Second)
	for {
		p.mu.Lock()
		status, restarts := p.status, p.restarts
		p.mu.Unlock()
		if status == "crashed" {
			if restarts != 5 {
				t.Fatal(restarts)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("crash fuse did not open", status, restarts)
		}
		time.Sleep(20 * time.Millisecond)
	}
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/runner/v1/health", nil))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("GET", "/runner/v1/health", nil)
	r.Header.Set("Authorization", "Bearer "+m.token)
	w = httptest.NewRecorder()
	m.ServeHTTP(w, r)
	var health Health
	_ = json.Unmarshal(w.Body.Bytes(), &health)
	if !health.OK || health.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		t.Fatal(w.Body.String())
	}
	time.Sleep(80 * time.Millisecond)
	p.mu.Lock()
	count := p.restarts
	p.mu.Unlock()
	if count != 5 {
		t.Fatal("continued retry after fuse")
	}
}
func TestConcurrentInstallPersistsOnlyReadyVersions(t *testing.T) {
	m := testManager(t)
	in := requestFor(t, nil)
	if _, err := m.Install(t.Context(), "demo", in); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(m.dir, "ready")
	upgrade := in
	upgrade.Version = "2.0.0"
	upgrade.Entrypoint.Env = map[string]string{"RUNNER_TEST_HELPER": "1", "GORACE": "atexit_sleep_ms=0", "READY_FILE": gate}
	done := make(chan error, 1)
	go func() { _, err := m.Install(t.Context(), "demo", upgrade); done <- err }()
	p, _ := m.get("demo", false)
	deadline := time.Now().Add(10 * time.Second)
	for {
		p.mu.Lock()
		waiting := p.state.Version == "2.0.0" && p.status == "starting"
		p.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upgrade did not reach readiness")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := m.Install(t.Context(), "other", in); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(m.dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var states []State
	if err = json.Unmarshal(raw, &states); err != nil {
		t.Fatal(err)
	}
	for _, state := range states {
		if state.PluginID == "demo" && state.Version != "1.0.0" {
			t.Fatal("another install committed an unready version", state)
		}
	}
	if err = os.WriteFile(gate, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
func TestLogsRedactSplitTokensPrivateKeysAndBoundHistory(t *testing.T) {
	ring := &logRing{secrets: []string{"test-token"}}
	stream := &logStream{ring: ring}
	stream.Write([]byte("Bearer test-"))
	stream.Write([]byte("token\n-----BEGIN PRIVATE KEY-----\nsecret\n"))
	stream.Write([]byte("-----END PRIVATE KEY-----\nnormal\n"))
	stream.flush()
	text := strings.Join(ring.snapshot(), "\n")
	if strings.Contains(text, "test-token") || strings.Contains(text, "secret") {
		t.Fatal(text)
	}
	for i := 0; i < 110; i++ {
		ring.add(strings.Repeat("中", 600))
	}
	lines := ring.snapshot()
	if len(lines) != 100 || len([]rune(lines[0])) != 512 {
		t.Fatal("unbounded logs")
	}
}
