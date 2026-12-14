package store

import (
	"bytes"
	"encoding/binary"
	"image"
	"os"
	"testing"
)

func TestAnimatedWebPPreviewPreservesOriginal(t *testing.T) {
	raw, err := os.ReadFile("testdata/chat-vision.webp")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	// Wrap the real lossless pixels in a normal animation's first ANMF node.
	frame := make([]byte, 16+len(raw)-12)
	for i := 0; i < 3; i++ {
		frame[6+i] = byte((cfg.Width - 1) >> (8 * i))
		frame[9+i] = byte((cfg.Height - 1) >> (8 * i))
	}
	copy(frame[16:], raw[12:])
	animated := webPFixture("VP8X", cfg.Width, cfg.Height, 0)
	animated[20] = 2
	header := make([]byte, 8)
	copy(header, "ANMF")
	binary.LittleEndian.PutUint32(header[4:8], uint32(len(frame)))
	animated = append(animated, header...)
	animated = append(animated, frame...)
	if len(frame)&1 != 0 {
		animated = append(animated, 0)
	}
	binary.LittleEndian.PutUint32(animated[4:8], uint32(len(animated)-8))
	original := append([]byte(nil), animated...)
	data, err := PrepareChatVisionImageSized(t.Context(), animated, 64, 4096)
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 64, 4096)
	if !bytes.Equal(animated, original) {
		t.Fatal("stored animation changed")
	}
}

func TestWebPCanvasCannotHideOversizePixelHeader(t *testing.T) {
	for _, kind := range []string{"VP8 ", "VP8L"} {
		raw := webPFixture("VP8X", 1, 1, 0)
		pixels := webPFixture(kind, 10000, 10000, 0)
		raw = append(raw, pixels[12:]...)
		binary.LittleEndian.PutUint32(raw[4:8], uint32(len(raw)-8))
		if _, err := PrepareChatVisionImageSized(t.Context(), raw, 1280, 4096); err == nil {
			t.Fatal("canvas hid oversized pixels", kind)
		}
	}
}

func TestWebPCompactsIntoFairImageBudget(t *testing.T) {
	raw, err := os.ReadFile("testdata/chat-vision.webp")
	if err != nil {
		t.Fatal(err)
	}
	data, err := PrepareChatVisionImageSized(t.Context(), raw, 128, 4096)
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, data, 128, 4096)
}

func TestSizedVisionSharesBudgetAcrossForwardImages(t *testing.T) {
	raw := noisePNG(t, 1600, 1000)
	for _, count := range []int{6, 20} {
		remaining := MaxChatVisionTurnBytes
		edge := 1280
		if count > 10 {
			edge = 1024
		}
		for i := 0; i < count; i++ {
			budget := min(MaxChatVisionBytes, remaining/(count-i))
			data, err := PrepareChatVisionImageSized(t.Context(), raw, edge, budget)
			if err != nil {
				t.Fatal(count, i, err)
			}
			assertPreview(t, data, edge, budget)
			remaining -= len(visionBytes(t, data))
		}
		if remaining < 0 {
			t.Fatal(count, remaining)
		}
	}
}
