//go:build integration

package store

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"strings"
	"testing"

	"lunarvow/internal/model"
)

func TestCommentImageAdmission(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	exec := func(sql string) {
		t.Helper()
		if _, e := s.Pool.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	exec("UPDATE profile_config SET avatar_enabled=true,avatar_min_score=7")
	exec("UPDATE sticker_global_config SET auto_collect=true,daily_auto_limit=1")
	frame := image.NewPaletted(image.Rect(0, 0, 96, 96), color.Palette{color.Black, color.White})
	second := image.NewPaletted(frame.Rect, frame.Palette)
	second.SetColorIndex(0, 0, 1)
	var b bytes.Buffer
	if e := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame, second}, Delay: []int{10, 20}}); e != nil {
		t.Fatal(e)
	}
	calls := 0
	evaluate := func(raw []byte, decision string, score int) {
		t.Helper()
		for range 2 {
			err := s.EvaluateCommentImage(ctx, raw, "test-source", func(ctx context.Context, data string, sticker, avatar bool) (model.CommentImageDecision, error) {
				calls++
				if !strings.HasPrefix(data, "data:image/") || sticker != (decision == "sticker") || avatar != (decision == "avatar") {
					t.Fatal(sticker, avatar, decision)
				}
				return model.CommentImageDecision{Decision: decision, StickerTag: "开心", StickerDescription: "笑", AvatarScore: score, AvatarDescription: "蓝色"}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	evaluate(b.Bytes(), "sticker", 0)
	var got []byte
	if e := s.Pool.QueryRow(ctx, `SELECT body FROM qq_media_items JOIN qq_media_blobs ON blob_sha=sha256 WHERE thread_id IS NULL AND tag='开心' AND description='笑' AND vision_state='done'`).Scan(&got); e != nil || !bytes.Equal(got, b.Bytes()) {
		t.Fatal(e, len(got))
	}
	evaluate(avatarPNG(t, 180, 180), "avatar", 9)
	evaluate(avatarPNG(t, 181, 181), "avatar", 2)
	exec("UPDATE profile_config SET avatar_enabled=false")
	evaluate(avatarPNG(t, 182, 182), "none", 0)
	var accepted, rejected int
	if e := s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM bot_profile_assets WHERE origin='surf' AND source_url='test-source' AND description='蓝色' AND taste_score=9),(SELECT count(*) FROM bot_profile_asset_rejected WHERE reason='taste_low')`).Scan(&accepted, &rejected); e != nil || accepted != 1 || rejected != 1 || calls != 3 {
		t.Fatal(e, accepted, rejected, calls)
	}
}

func TestCommentImageRechecksSettingsAfterVision(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	for _, decision := range []string{"avatar", "sticker"} {
		if _, err := s.Pool.Exec(ctx, "UPDATE profile_config SET avatar_enabled=true; UPDATE sticker_global_config SET auto_collect=true"); err != nil {
			t.Fatal(err)
		}
		called := false
		err := s.EvaluateCommentImage(ctx, avatarPNG(t, 200, 200), "source", func(ctx context.Context, _ string, stickers, avatars bool) (model.CommentImageDecision, error) {
			called = true
			if !stickers || !avatars {
				t.Fatal("both destinations should be available")
			}
			_, err := s.Pool.Exec(ctx, "UPDATE profile_config SET avatar_enabled=false; UPDATE sticker_global_config SET auto_collect=false")
			return model.CommentImageDecision{Decision: decision, StickerTag: "开心", AvatarScore: 10}, err
		})
		if err != nil || !called {
			t.Fatal(decision, err, called)
		}
		var saved bool
		if err = s.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM bot_profile_assets) OR EXISTS(SELECT FROM qq_media_items)").Scan(&saved); err != nil || saved {
			t.Fatal(decision, err, saved)
		}
	}
}
