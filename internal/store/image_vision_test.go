package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

func visionBytes(t *testing.T, data string) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(data[strings.IndexByte(data, ',')+1:])
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(8))
	_, _ = rng.Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assertPreview(t *testing.T, data string, edge, budget int) {
	t.Helper()
	raw := visionBytes(t, data)
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != "jpeg" || max(cfg.Width, cfg.Height) > edge || len(raw) > budget {
		t.Fatal(format, cfg, len(raw), err)
	}
}

func TestChatLargeImagesAndStickerPreview(t *testing.T) {
	// The PNG really exceeds 10 MiB but fits the independent chat limit.
	raw := noisePNG(t, 2400, 1600)
	if len(raw) <= MaxStickerBytes || len(raw) > sticker.MaxChatImageBytes {
		t.Fatal("fixture size", len(raw))
	}
	data, err := PrepareChatVisionImage(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 1920, MaxChatVisionBytes)
	if data, err = PrepareChatVisionImage(t.Context(), raw, 80<<10); err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 1920, 80<<10)

	stickerRaw := noisePNG(t, 1024, 768)
	before := append([]byte(nil), stickerRaw...)
	data, err = stickerVisionData(t.Context(), stickerRaw)
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 1024, 1<<20)
	if !bytes.Equal(before, stickerRaw) {
		t.Fatal("preview mutated stored bytes")
	}
	var large bytes.Buffer
	if err = png.Encode(&large, image.NewGray(image.Rect(0, 0, 4000, 3000))); err != nil {
		t.Fatal(err)
	}
	data, err = PrepareChatVisionImage(t.Context(), large.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 1920, MaxChatVisionBytes)
	large.Reset()
	if err = jpeg.Encode(&large, image.NewGray(image.Rect(0, 0, 4000, 3000)), &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	data, err = PrepareChatVisionImage(t.Context(), large.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 1920, MaxChatVisionBytes)
}

func TestVisionRejectsBombsBeforeDecode(t *testing.T) {
	raw := noisePNG(t, 1, 1)
	// A valid IHDR CRC with dimensions >48MP; no huge pixel allocation needed.
	binary.BigEndian.PutUint32(raw[16:20], 8000)
	binary.BigEndian.PutUint32(raw[20:24], 8000)
	binary.BigEndian.PutUint32(raw[29:33], crc32.ChecksumIEEE(raw[12:29]))
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err != nil || cfg.Width != 8000 {
		t.Fatal("invalid fixture", cfg, err)
	}
	for _, body := range [][]byte{nil, raw, make([]byte, sticker.MaxChatImageBytes+1)} {
		if _, err := PrepareChatVisionImage(t.Context(), body); err == nil {
			t.Fatal("bomb accepted")
		}
	}
	if _, err := PrepareChatVisionImage(t.Context(), noisePNG(t, 1, 1), 0); err == nil {
		t.Fatal("zero remaining budget accepted")
	}
}

func webPFixture(kind string, w, h int, padding int) []byte {
	var chunk []byte
	switch kind {
	case "VP8 ":
		chunk = make([]byte, 10)
		copy(chunk[3:], []byte{0x9d, 1, 0x2a})
		binary.LittleEndian.PutUint16(chunk[6:], uint16(w))
		binary.LittleEndian.PutUint16(chunk[8:], uint16(h))
	case "VP8L":
		chunk = make([]byte, 5)
		chunk[0] = 0x2f
		binary.LittleEndian.PutUint32(chunk[1:], uint32(w-1)|uint32(h-1)<<14)
	case "VP8X":
		chunk = make([]byte, 10)
		for i := 0; i < 3; i++ {
			chunk[4+i], chunk[7+i] = byte((w-1)>>(8*i)), byte((h-1)>>(8*i))
		}
	}
	raw := make([]byte, 20+len(chunk)+(len(chunk)&1))
	copy(raw, "RIFF")
	copy(raw[8:], "WEBP"+kind)
	binary.LittleEndian.PutUint32(raw[16:], uint32(len(chunk)))
	copy(raw[20:], chunk)
	if padding > 0 {
		p := make([]byte, 8+padding+(padding&1))
		copy(p, "JUNK")
		binary.LittleEndian.PutUint32(p[4:], uint32(padding))
		raw = append(raw, p...)
	}
	binary.LittleEndian.PutUint32(raw[4:], uint32(len(raw)-8))
	return raw
}

func TestWebPHeadersAndBudgets(t *testing.T) {
	for _, kind := range []string{"VP8 ", "VP8L", "VP8X"} {
		raw := webPFixture(kind, 640, 480, 0)
		w, h, err := webPDimensions(raw)
		if err != nil || w != 640 || h != 480 {
			t.Fatal(kind, w, h, err)
		}
		data, err := PrepareChatVisionImage(t.Context(), raw)
		if err != nil || !strings.HasPrefix(data, "data:image/webp;base64,") || !bytes.Equal(visionBytes(t, data), raw) {
			t.Fatal(kind, err)
		}
		if _, err := PrepareChatVisionImage(t.Context(), raw, len(raw)-1); err == nil {
			t.Fatal("remaining budget ignored")
		}
		for _, bad := range [][]byte{raw[:len(raw)-1], webPFixture(kind, 10000, 10000, 0), webPFixture(kind, 640, 480, 4<<20)} {
			if _, err := PrepareChatVisionImage(t.Context(), bad); err == nil {
				t.Fatal("bad WebP accepted", kind)
			}
		}
	}
	rawAtLimit := webPFixture("VP8X", 640, 480, (4<<20)-38)
	if len(rawAtLimit) != 4<<20 {
		t.Fatal("fixture size", len(rawAtLimit))
	}
	if _, err := PrepareChatVisionImage(t.Context(), rawAtLimit); err != nil {
		t.Fatal("4 MiB WebP rejected", err)
	}
	raw := webPFixture("VP8X", 640, 480, 0)
	raw[8] = 'X'
	if _, err := PrepareChatVisionImage(t.Context(), raw); err == nil {
		t.Fatal("invalid WEBP signature accepted")
	}
}

func TestAnimatedPreviewAndGIFBomb(t *testing.T) {
	img := image.NewPaletted(image.Rect(0, 0, 512, 512), color.Palette{color.Black, color.White})
	rng := rand.New(rand.NewSource(4))
	for i := range img.Pix {
		img.Pix[i] = byte(rng.Intn(2))
	}
	animation := &gif.GIF{}
	for i := 0; i < 160; i++ {
		animation.Image = append(animation.Image, img)
		animation.Delay = append(animation.Delay, 5)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, animation); err != nil || buf.Len() <= 5<<20 || buf.Len() > MaxStickerBytes {
		t.Fatal("fixture", buf.Len(), err)
	}
	raw := buf.Bytes()
	before := append([]byte(nil), raw...)
	data, err := stickerVisionData(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 1024, 1<<20)
	clean, err := stickerPixelsContext(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(clean))
	if err != nil || len(decoded.Image) != 160 || !bytes.Equal(before, raw) {
		t.Fatal("animation changed", err)
	}
	// Two compressed frames with huge frame dimensions exceed the aggregate cap.
	for pos := 0; pos+10 < len(raw); pos++ {
		if raw[pos] == 0x2c && bytes.Equal(raw[pos+1:pos+5], []byte{0, 0, 0, 0}) {
			binary.LittleEndian.PutUint16(raw[pos+5:], 65535)
			binary.LittleEndian.PutUint16(raw[pos+7:], 65535)
			break
		}
	}
	if gifWithinBudget(raw) {
		t.Fatal("GIF pixel bomb accepted")
	}
}

func TestSharedDecodeGateCancellationAndConcurrency(t *testing.T) {
	// No filesystem calls exist in the image pipeline, even when TMP is unusable.
	t.Setenv("TMP", "Z:/lunarvow-nonexistent-readonly")
	t.Setenv("TEMP", "Z:/lunarvow-nonexistent-readonly")
	t.Setenv("TMPDIR", "/lunarvow-nonexistent-readonly")
	raw := noisePNG(t, 2000, 1200)
	release, err := acquireImageDecode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := PrepareChatVisionImage(ctx, raw); err == nil {
		t.Fatal("waiting decoder ignored cancellation")
	}
	if _, err := stickerPixelsContext(ctx, raw); err == nil {
		t.Fatal("sticker decoder bypassed shared gate")
	}
	release()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Go(func() {
			if _, err := PrepareChatVisionImage(t.Context(), raw); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(imageDecodeSlot) != 0 {
		t.Fatal("decode slot leaked")
	}
}

func TestKnownChatStickerSQLNoBareTag(t *testing.T) {
	// qq_media_items already has a scalar tag column alongside the tags array.
	if regexp.MustCompile(`(?i)(^|[^.\w])tag\b`).MatchString(knownChatStickerSQL) {
		t.Fatal("knownChatSticker must qualify the unnested tag to avoid ambiguity with qq_media_items.tag")
	}
}

func TestLargeChatPhotoSkipsStickerPixels(t *testing.T) {
	// Allocate the fixture outside the deadline measuring the lookup.
	raw := make([]byte, MaxStickerBytes+1)
	// A held gate proves this path does no pixel decoding or database IO.
	release, err := acquireImageDecode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	known, _, err := (&QQStore{}).KnownChatSticker(ctx, "", qq.Segment{}, raw)
	if known || err != nil || ctx.Err() != nil {
		t.Fatal("large photo went through sticker decoding", err)
	}
}
