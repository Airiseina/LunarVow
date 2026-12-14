package store

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"testing"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/surf"
)

func avatarPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPrepareAvatarCandidate(t *testing.T) {
	frame := image.NewPaletted(image.Rect(0, 0, 128, 128), color.Palette{color.Black, color.White})
	var animation bytes.Buffer
	if err := gif.EncodeAll(&animation, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{3, 3}}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{avatarPNG(t, 128, 128), animation.Bytes()} {
		got, err := prepareAvatarCandidate(t.Context(), raw)
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatal("original bytes changed", err)
		}
	}
	webp := webPFixture("VP8X", 256, 256, 0)
	frameChunk := make([]byte, 24)
	copy(frameChunk, "ANMF")
	binary.LittleEndian.PutUint32(frameChunk[4:], 16)
	webp = append(webp, frameChunk...)
	binary.LittleEndian.PutUint32(webp[4:], uint32(len(webp)-8))
	if got, err := prepareAvatarCandidate(t.Context(), webp); err != nil || !bytes.Equal(got, webp) {
		t.Fatal("small animated WebP changed", err)
	}
	largeWebP := append(append([]byte{}, webp...), make([]byte, 2<<20)...)
	binary.LittleEndian.PutUint32(largeWebP[4:], uint32(len(largeWebP)-8))
	if got, err := prepareAvatarCandidate(t.Context(), largeWebP); err != nil || got != nil {
		t.Fatal("large WebP animation flattened", len(got), err)
	}
	largeGIF := append(append([]byte{}, animation.Bytes()...), make([]byte, 2<<20)...)
	if got, err := prepareAvatarCandidate(t.Context(), largeGIF); err != nil || got != nil {
		t.Fatal("oversized animation", len(got), err)
	}
	for _, size := range [][2]int{{127, 128}, {128, 300}} {
		if _, err := prepareAvatarCandidate(t.Context(), avatarPNG(t, size[0], size[1])); err == nil {
			t.Fatal(size)
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, 1600, 1600))
	rng := rand.New(rand.NewSource(7))
	_, _ = rng.Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	for _, format := range []string{"png", "jpeg"} {
		var b bytes.Buffer
		var err error
		if format == "png" {
			err = png.Encode(&b, img)
		} else {
			err = jpeg.Encode(&b, img, &jpeg.Options{Quality: 100})
		}
		if err != nil {
			t.Fatal(err)
		}
		if b.Len() <= 2<<20 {
			t.Fatal("fixture too small", b.Len())
		}
		got, err := prepareAvatarCandidate(t.Context(), b.Bytes())
		if err != nil || len(got) > 2<<20 || surf.ValidateAvatarImage(got) != nil {
			t.Fatal(format, len(got), err)
		}
	}
	if len(imageDecodeSlot) != 0 {
		t.Fatal("decode slot leaked")
	}
}

func TestPokeSocialContext(t *testing.T) {
	c := socialContext{Account: "10001", Segments: []qq.Segment{{Type: "poke"}}}
	if renderSocial("", c, false) != "[戳了戳你]" || renderSocial("", c, true) != "[戳了戳你]" || !addressedToBot(c) || socialDirection(c) != "戳了戳你" {
		t.Fatal(c)
	}
}
