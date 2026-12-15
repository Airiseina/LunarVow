// Package pluginrunner runs administrator-installed binaries in a separate service.
// It has only standard-library dependencies and is never linked into bot's runtime.
package pluginrunner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Entrypoint struct {
	Binary string            `json:"binary" yaml:"binary"`
	Args   []string          `json:"args" yaml:"args"`
	Env    map[string]string `json:"env" yaml:"env"`
}
type InstallRequest struct {
	BotBaseURL    string     `json:"bot_base_url,omitempty"`
	PluginToken   string     `json:"plugin_token,omitempty"`
	Version       string     `json:"version"`
	ArtifactURL   string     `json:"artifact_url"`
	DownloadProxy string     `json:"download_proxy"`
	SHA256        string     `json:"sha256"`
	MaxBytes      int64      `json:"max_bytes"`
	Entrypoint    Entrypoint `json:"entrypoint"`
}
type InstallResult struct {
	PluginID    string `json:"plugin_id"`
	Version     string `json:"version"`
	EndpointURL string `json:"endpoint_url"`
	BearerToken string `json:"bearer_token"`
	Status      string `json:"status"`
}

var component = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)

func validComponent(s string) bool { return component.MatchString(s) && s != "." && s != ".." }
func HTTPURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https")
}

// JoinProxy supports both path prefixes and query-based download proxies.
func JoinProxy(proxy, target string) string {
	if proxy != "" && !strings.HasSuffix(proxy, "/") && !strings.HasSuffix(proxy, "?") && !strings.HasSuffix(proxy, "=") {
		proxy += "/"
	}
	return proxy + target
}

func contained(root, name string) (string, error) {
	// Tar paths are slash-separated, but also reject Windows separators/volumes.
	if name == "" || strings.ContainsAny(name, `\:`) || strings.HasPrefix(name, "/") {
		return "", errors.New("archive path is not relative")
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", errors.New("archive path traversal")
		}
	}
	p := filepath.Join(root, filepath.FromSlash(name))
	rel, e := filepath.Rel(root, p)
	if e != nil || !filepath.IsLocal(rel) {
		return "", errors.New("path escapes release directory")
	}
	return p, nil
}

func extract(r io.Reader, root string, limit int64) error {
	gz, e := gzip.NewReader(r)
	if e != nil {
		return e
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	files := 0
	for {
		h, e := tr.Next()
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
		p, e := contained(root, h.Name)
		if e != nil {
			return e
		}
		files++
		total += h.Size
		if files > 8192 || h.Size < 0 || total > limit {
			return errors.New("expanded archive exceeds limit")
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if e = os.MkdirAll(p, 0700); e != nil {
				return e
			}
		case tar.TypeReg, tar.TypeRegA:
			if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
				return e
			}
			f, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return e
			}
			_, e = io.CopyN(f, tr, h.Size)
			closeErr := f.Close()
			if e != nil {
				return e
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return errors.New("archive links and special files are not supported")
		}
	}
}
func (m *Manager) stage(ctx context.Context, id string, in InstallRequest) (string, error) {
	if !validComponent(id) || !validComponent(in.Version) {
		return "", errors.New("invalid plugin ID or version")
	}
	if !HTTPURL(in.ArtifactURL) || (in.DownloadProxy != "" && !HTTPURL(in.DownloadProxy)) {
		return "", errors.New("invalid download URL")
	}
	checksum, e := hex.DecodeString(in.SHA256)
	if e != nil || len(checksum) != sha256.Size {
		return "", errors.New("SHA-256 is required")
	}
	maxBytes := in.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	if maxBytes > 64<<20 {
		return "", errors.New("download limit exceeds 64 MiB")
	}
	releases := filepath.Join(m.dir, id, "releases")
	if e = os.MkdirAll(releases, 0700); e != nil {
		return "", e
	}
	tmp, e := os.MkdirTemp(releases, ".stage-")
	if e != nil {
		return "", e
	}
	staged := false
	defer func() {
		if !staged {
			_ = os.RemoveAll(tmp)
		}
	}()
	archive, e := os.CreateTemp(releases, ".download-")
	if e != nil {
		return "", e
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, JoinProxy(in.DownloadProxy, in.ArtifactURL), nil)
	if e != nil {
		return "", errors.New("invalid download request")
	}
	res, e := m.client.Do(req)
	if e != nil {
		return "", errors.New("artifact download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("artifact returned HTTP %d", res.StatusCode)
	}
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(res.Body, maxBytes+1))
	if e != nil {
		return "", e
	}
	if n > maxBytes {
		return "", errors.New("artifact exceeds download limit")
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), in.SHA256) {
		return "", errors.New("SHA-256 mismatch")
	}
	if _, e = archive.Seek(0, io.SeekStart); e != nil {
		return "", e
	}
	if e = extract(archive, tmp, 256<<20); e != nil {
		return "", e
	}
	binary, e := contained(tmp, in.Entrypoint.Binary)
	if e != nil {
		return "", e
	}
	info, e := os.Lstat(binary)
	if e != nil || !info.Mode().IsRegular() {
		return "", errors.New("entrypoint is not a regular file")
	}
	if e = os.Chmod(binary, 0700); e != nil {
		return "", e
	}
	// Install owns promotion and cleanup after stopping the current process.
	staged = true
	return tmp, nil
}
