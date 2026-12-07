package pluginrunner

import (
	"archive/tar"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJoinProxy(t *testing.T) {
	target := "https://github.com/owner/repo/releases/file.tar.gz"
	for _, tc := range []struct{ proxy, want string }{
		{"", target},
		{"https://gh-proxy.com", "https://gh-proxy.com/" + target},
		{"https://gh-proxy.com/", "https://gh-proxy.com/" + target},
		{"http://proxy.local/download?", "http://proxy.local/download?" + target},
		{"http://proxy.local/download?url=", "http://proxy.local/download?url=" + target},
	} {
		if got := JoinProxy(tc.proxy, target); got != tc.want {
			t.Errorf("JoinProxy(%q) = %q, want %q", tc.proxy, got, tc.want)
		}
	}
}

func TestArtifactDownloadJoinsProxyWithoutSlash(t *testing.T) {
	m := testManager(t)
	data := tarBytes(t, []*tar.Header{{Name: "helper", Mode: 0700, Size: 1}}, [][]byte{[]byte("x")})
	_, sum := serveArtifact(t, data)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/https://artifact.test/helper.tar.gz" {
			t.Error(r.URL)
		}
		w.Write(data)
	}))
	defer proxy.Close()
	dir, err := m.stage(t.Context(), "demo", InstallRequest{Version: "1.0.0", ArtifactURL: "https://artifact.test/helper.tar.gz", DownloadProxy: proxy.URL, SHA256: sum, Entrypoint: Entrypoint{Binary: "helper"}})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if b, err := os.ReadFile(filepath.Join(dir, "helper")); err != nil || string(b) != "x" {
		t.Fatal("staged archive missing", err)
	}
}

func TestSameVersionReinstallUsesNewBinaryAndRollsBackBadPackage(t *testing.T) {
	m := testManager(t)
	in := requestFor(t, nil)
	if _, err := m.Install(t.Context(), "demo", in); err != nil {
		t.Fatal(err)
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	marker := strings.Repeat("new-binary", 4)[:32]
	binary = append(binary, []byte(marker)...)
	archive := tarBytes(t, []*tar.Header{{Name: "helper.exe", Mode: 0700, Size: int64(len(binary))}}, [][]byte{binary})
	in.ArtifactURL, in.SHA256 = serveArtifact(t, archive)
	if _, err = m.Install(t.Context(), "demo", in); err != nil {
		t.Fatal("same-version replacement failed", err)
	}
	server := httptest.NewServer(m)
	defer server.Close()
	assertBinary := func() {
		t.Helper()
		res, e := server.Client().Get(server.URL + "/p/demo/binary-tail")
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		tail, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != 200 || string(tail) != marker {
			t.Fatal("old binary is still executing", res.StatusCode, string(tail), e)
		}
	}
	assertBinary()
	bad := in
	broken := []byte("invalid executable")
	bad.ArtifactURL, bad.SHA256 = serveArtifact(t, tarBytes(t, []*tar.Header{{Name: "helper.exe", Mode: 0700, Size: int64(len(broken))}}, [][]byte{broken}))
	m.readyTimeout = 300 * time.Millisecond
	if _, err = m.Install(t.Context(), "demo", bad); err == nil {
		t.Fatal("bad same-version install succeeded")
	}
	assertBinary()
	entries, err := os.ReadDir(filepath.Join(m.dir, "demo", "releases"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != in.Version {
		t.Fatal("staging or rollback directories leaked", entries)
	}
}

func TestFailedInitialInstallRemovesReleaseAndCanRetryVersion(t *testing.T) {
	m := testManager(t)
	in := requestFor(t, map[string]string{"FAIL_READY": "1"})
	m.readyTimeout = 300 * time.Millisecond
	if _, err := m.Install(t.Context(), "demo", in); err == nil {
		t.Fatal("bad package succeeded")
	}
	if _, err := os.Stat(filepath.Join(m.dir, "demo", "releases", in.Version)); !os.IsNotExist(err) {
		t.Fatal("bad version left behind", err)
	}
	delete(in.Entrypoint.Env, "FAIL_READY")
	m.readyTimeout = 10 * time.Second
	if _, err := m.Install(t.Context(), "demo", in); err != nil {
		t.Fatal("same version could not be retried", err)
	}
}
