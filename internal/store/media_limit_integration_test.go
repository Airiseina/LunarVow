//go:build integration

package store

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

func TestMigrationEightMediaBlobLimit(t *testing.T) {
	s := profileAssetDB(t) // Applies every embedded goose migration, including 00008.
	for i, size := range []int{5<<20 + 1, MaxStickerBytes, MaxStickerBytes + 1} {
		key := strings.Repeat(string(rune('a'+i)), 64)
		_, err := s.Pool.Exec(t.Context(), `INSERT INTO qq_media_blobs(sha256,body) VALUES($1,$2)`, key, bytes.Repeat([]byte{1}, size))
		if (err == nil) != (size <= MaxStickerBytes) {
			t.Fatal(size, err)
		}
	}
}

func TestKnownChatStickerKeyHitDoesNotDecode(t *testing.T) {
	s := profileAssetDB(t)
	seg := qq.Segment{Type: "image", Data: map[string]string{"file": "0123456789abcdef0123456789abcdef.png"}}
	key, _ := sticker.Reference(seg)
	_, err := s.Pool.Exec(t.Context(), `INSERT INTO qq_media_items(source_id,asset_key,face_id,state,tags) VALUES($1,$2,'1','ready',ARRAY['开心'])`, s.SourceID, key)
	if err != nil {
		t.Fatal(err)
	}
	release, err := acquireImageDecode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	known, tags, err := s.KnownChatSticker(ctx, "00000000-0000-0000-0000-000000000001", seg, []byte("corrupt pixels should never be inspected"))
	if err != nil || !known || len(tags) != 1 || tags[0] != "开心" {
		t.Fatal(known, tags, err)
	}
}
