package store

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"testing"
)

func TestStickerPreservesAnimationWithinBudget(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second.SetColorIndex(0, 0, 1)
	animation := &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{4, 9}, LoopCount: 3}
	var raw bytes.Buffer
	if err := gif.EncodeAll(&raw, animation); err != nil {
		t.Fatal(err)
	}
	clean, err := stickerPixelsContext(t.Context(), raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(clean))
	if err != nil || len(decoded.Image) != 2 || decoded.Delay[1] != 9 || decoded.LoopCount != 3 || decoded.Image[1].ColorIndexAt(0, 0) != 1 {
		t.Fatal("animated sticker was flattened", err)
	}
	animation.Image = make([]*image.Paletted, 300)
	animation.Delay = make([]int, 300)
	for i := range animation.Image {
		animation.Image[i] = first
	}
	raw.Reset()
	if err = gif.EncodeAll(&raw, animation); err != nil {
		t.Fatal(err)
	}
	if _, err = stickerPixelsContext(t.Context(), raw.Bytes()); err != nil {
		t.Fatal("legal 300-frame animation rejected", err)
	}
	animation.Image = make([]*image.Paletted, 385)
	animation.Delay = make([]int, 385)
	for i := range animation.Image {
		animation.Image[i] = first
	}
	raw.Reset()
	if err = gif.EncodeAll(&raw, animation); err != nil {
		t.Fatal(err)
	}
	if _, err = stickerPixelsContext(t.Context(), raw.Bytes()); err == nil {
		t.Fatal("excessive animation frames accepted")
	}
}
