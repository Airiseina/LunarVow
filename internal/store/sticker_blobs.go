package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/storage"
)

type stickerBlob struct {
	sha, pgSHA, backend, key string
	release                  func()
}

// Serialize an object's import and last-reference deletion across runtime/panel workers.
// This lock covers HTTP without holding a database transaction or affecting chat turns.
var stickerObjects = struct {
	sync.Mutex
	entries map[string]*stickerObjectLock
}{entries: map[string]*stickerObjectLock{}}

type stickerObjectLock struct {
	token chan struct{}
	users int
}

func lockStickerObject(ctx context.Context, backend, key string) (func(), error) {
	digest := strings.TrimSuffix(path.Base(key), path.Ext(key))
	identity := backend + ":" + digest
	stickerObjects.Lock()
	entry := stickerObjects.entries[identity]
	if entry == nil {
		entry = &stickerObjectLock{token: make(chan struct{}, 1)}
		stickerObjects.entries[identity] = entry
	}
	entry.users++
	stickerObjects.Unlock()
	forget := func() {
		stickerObjects.Lock()
		entry.users--
		if entry.users == 0 {
			delete(stickerObjects.entries, identity)
		}
		stickerObjects.Unlock()
	}
	select {
	case entry.token <- struct{}{}:
		return func() { <-entry.token; forget() }, nil
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}

func (l Library) blobStore() storage.BlobStore {
	if l.Blobs != nil {
		return l.Blobs
	}
	return storage.PGBlobStore{Pool: l.Pool}
}
func putSticker(ctx context.Context, store storage.BlobStore, raw []byte) (stickerBlob, error) {
	sum := sha256.Sum256(raw)
	b := stickerBlob{sha: hex.EncodeToString(sum[:]), backend: store.Backend()}
	release, err := lockStickerObject(ctx, b.backend, b.sha)
	if err != nil {
		return b, err
	}
	b.release = release
	content := http.DetectContentType(raw)
	ext := "png"
	if content == "image/gif" {
		ext = "gif"
	}
	if content == "image/jpeg" {
		ext = "jpg"
	}
	key, err := store.Put(ctx, b.sha, ext, raw, content)
	if err != nil {
		release()
		b.release = nil
	}
	b.key = key
	if b.backend == "pg" {
		b.pgSHA = b.sha
	}
	return b, err
}
func getStickerBlob(ctx context.Context, pool *pgxpool.Pool, blobs storage.BlobStore, backend, key string) ([]byte, error) {
	if backend == "pg" {
		return (storage.PGBlobStore{Pool: pool}).Get(ctx, key)
	}
	if blobs == nil || blobs.Backend() != backend {
		return nil, errors.New("未配置表情对象存储")
	}
	return blobs.Get(ctx, key)
}

// Revocations commit before this best-effort cleanup. Shared objects remain available.
func (l Library) cleanupStickerBlob(ctx context.Context, backend, key string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return l.cleanupStickerBlobWithContext(cleanup, backend, key)
}

func (l Library) cleanupStickerBlobWithContext(ctx context.Context, backend, key string) error {
	if key == "" {
		return nil
	}
	cleanup := ctx
	release, err := lockStickerObject(cleanup, backend, key)
	if err != nil {
		slog.WarnContext(ctx, "表情对象清理延后", "storage_backend", backend, "reason", "对象仍在使用或清理已超时")
		return nil
	}
	defer release()
	var used bool
	err = l.Pool.QueryRow(cleanup, `SELECT EXISTS(SELECT FROM qq_media_items WHERE state<>'revoked' AND ((storage_backend='pg' AND blob_sha=$2) OR (storage_backend=$1 AND storage_key=$2)))`, backend, key).Scan(&used)
	if err != nil {
		slog.WarnContext(ctx, "表情对象清理延后", "storage_backend", backend, "reason", "无法查询对象引用")
		return nil
	}
	if used {
		return nil
	}
	var blobs storage.BlobStore = storage.PGBlobStore{Pool: l.Pool}
	if backend != "pg" {
		blobs = l.Blobs
	}
	if blobs == nil || blobs.Backend() != backend {
		return nil
	}
	if err = blobs.Delete(cleanup, key); err != nil {
		slog.WarnContext(ctx, "表情对象清理延后", "storage_backend", backend, "reason", err.Error())
	}
	return nil
}

type StickerConfig struct {
	AutoCollect   bool `json:"auto_collect"`
	AutoSend      bool `json:"auto_send"`
	MinTasteScore int  `json:"min_taste_score"`
	MaxItems      int  `json:"max_items"`
}

func (l Library) StickerConfig(ctx context.Context) (StickerConfig, error) {
	var c StickerConfig
	err := l.Pool.QueryRow(ctx, `SELECT auto_collect,auto_send,min_taste_score,max_items FROM sticker_global_config`).Scan(&c.AutoCollect, &c.AutoSend, &c.MinTasteScore, &c.MaxItems)
	return c, err
}
func (l Library) SetStickerConfig(ctx context.Context, c StickerConfig) error {
	if c.MinTasteScore < 1 || c.MinTasteScore > 10 || c.MaxItems < 20 || c.MaxItems > 5000 {
		return InputError("品味门槛应为1～10分，容量应为20～5000张")
	}
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `UPDATE sticker_global_config SET auto_collect=$1,auto_send=$2,min_taste_score=$3,max_items=$4,updated_at=now()`, c.AutoCollect, c.AutoSend, c.MinTasteScore, c.MaxItems)
	if err != nil {
		return err
	}
	items, err := evictStickers(ctx, tx, c.MaxItems)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if len(items) > 0 {
		slog.InfoContext(ctx, "表情库达到容量上限，已淘汰低频旧图", "count", len(items), "max_items", c.MaxItems)
	}
	l.cleanupEvictedStickers(ctx, items)
	return nil
}
