// Package storage owns sticker bytes; metadata and permissions remain in store.
package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type BlobStore interface {
	Backend() string
	Put(context.Context, string, string, []byte, string) (string, error)
	Get(context.Context, string) ([]byte, error)
	Delete(context.Context, string) error
	NapCatURL(string) string
}

type PGBlobStore struct{ Pool *pgxpool.Pool }

func (p PGBlobStore) Backend() string         { return "pg" }
func (p PGBlobStore) NapCatURL(string) string { return "" }
func (p PGBlobStore) Put(ctx context.Context, sha, ext string, data []byte, contentType string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(64021)`); err != nil {
		return "", err
	}
	var room bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_blobs WHERE sha256=$1) OR (SELECT coalesce(sum(octet_length(body)),0) FROM qq_media_blobs)+$2<=512*1024*1024`, sha, len(data)).Scan(&room); err != nil {
		return "", err
	}
	if !room {
		return "", errors.New("表情存储已满")
	}
	if _, err = tx.Exec(ctx, `INSERT INTO qq_media_blobs(sha256,body) VALUES($1,$2) ON CONFLICT DO NOTHING`, sha, data); err != nil {
		return "", err
	}
	return sha, tx.Commit(ctx)
}
func (p PGBlobStore) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var raw []byte
	err := p.Pool.QueryRow(ctx, `SELECT body FROM qq_media_blobs WHERE sha256=$1`, key).Scan(&raw)
	return raw, err
}
func (p PGBlobStore) Delete(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := p.Pool.Exec(ctx, `DELETE FROM qq_media_blobs b WHERE sha256=$1 AND NOT EXISTS(SELECT FROM qq_media_items m WHERE m.blob_sha=b.sha256)`, key)
	return err
}

type SeaweedFSBlobStore struct {
	FilerURL, Prefix, NapCatBase string
	Client                       *http.Client
}

// PluginStore keeps external producer images separate from collected stickers.
func PluginStore(blobs BlobStore) BlobStore {
	switch value := blobs.(type) {
	case SeaweedFSBlobStore:
		value.Prefix = "/buckets/lunarvow/plugins"
		return value
	case *SeaweedFSBlobStore:
		copy := *value
		copy.Prefix = "/buckets/lunarvow/plugins"
		return copy
	default:
		return blobs
	}
}

// PluginImageKey reverses a hosted plugin URL, including configured path/query prefixes.
func PluginImageKey(blobs BlobStore, imageURL string) (string, bool) {
	base, err := url.Parse(blobs.NapCatURL(""))
	if err != nil {
		return "", false
	}
	image, err := url.Parse(imageURL)
	if err != nil || image.Scheme != base.Scheme || image.Host != base.Host || image.RawQuery != base.RawQuery {
		return "", false
	}
	prefix := strings.TrimRight(base.Path, "/") + "/"
	if !strings.HasPrefix(image.Path, prefix) {
		return "", false
	}
	key := "/" + strings.TrimPrefix(image.Path, prefix)
	return key, strings.HasPrefix(key, "/buckets/lunarvow/plugins/")
}

func (s SeaweedFSBlobStore) Backend() string { return "seaweedfs" }
func blobURL(base, key string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + strings.TrimLeft(key, "/")
	return u.String()
}
func (s SeaweedFSBlobStore) NapCatURL(key string) string {
	base := s.NapCatBase
	if base == "" {
		base = s.FilerURL
	}
	return blobURL(base, key)
}
func (s SeaweedFSBlobStore) request(ctx context.Context, method, key string, data []byte, contentType string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, blobURL(s.FilerURL, key), bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("SeaweedFS 地址无效")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("SeaweedFS 请求失败或超时")
	}
	defer resp.Body.Close()
	if method == http.MethodDelete && resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("SeaweedFS HTTP %d", resp.StatusCode)
	}
	if method != http.MethodGet {
		return nil, nil
	}
	if resp.ContentLength > 10<<20 {
		return nil, errors.New("SeaweedFS 图片读取失败或超过 10 MiB")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (10<<20)+1))
	if err != nil || len(raw) > 10<<20 {
		return nil, errors.New("SeaweedFS 图片读取失败或超过 10 MiB")
	}
	return raw, nil
}
func (s SeaweedFSBlobStore) Put(ctx context.Context, sha, ext string, data []byte, contentType string) (string, error) {
	prefix := s.Prefix
	if prefix == "" {
		prefix = "/buckets/lunarvow/stickers"
	}
	key := strings.TrimRight(prefix, "/") + "/" + sha + "." + ext
	_, err := s.request(ctx, http.MethodPut, key, data, contentType)
	return key, err
}
func (s SeaweedFSBlobStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.request(ctx, http.MethodGet, key, nil, "")
}
func (s SeaweedFSBlobStore) Delete(ctx context.Context, key string) error {
	_, err := s.request(ctx, http.MethodDelete, key, nil, "")
	return err
}
