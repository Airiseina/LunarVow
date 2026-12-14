package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"net/http"

	_ "golang.org/x/image/webp" // Pure Go decoding for budgeted WebP previews.

	"lunarvow/internal/worker/sticker"
)

const MaxChatVisionBytes = 1536 << 10
const MaxChatVisionTurnBytes = 8 << 20

// All sticker and chat pixel decoding shares this slot. Never hold it during IO.
var imageDecodeSlot = make(chan struct{}, 1)

func acquireImageDecode(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case imageDecodeSlot <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-imageDecodeSlot
			return nil, err
		}
		return func() { <-imageDecodeSlot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// cappedImageBuffer bounds encoded output even for incompressible pixels.
type cappedImageBuffer struct {
	bytes.Buffer
	limit int
}

func (b *cappedImageBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("image encoding exceeds budget")
	}
	return b.Buffer.Write(p)
}

func imageDataURL(mime string, raw []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

// PrepareChatVisionImage strips metadata and keeps each image and the whole turn
// bounded. The optional budget is the remaining decoded-byte allowance.
func PrepareChatVisionImage(ctx context.Context, raw []byte, remaining ...int) (string, error) {
	budget := MaxChatVisionBytes
	if bytes.HasPrefix(raw, []byte("RIFF")) {
		budget = 4 << 20
	}
	if len(remaining) > 0 {
		budget = min(budget, remaining[0])
	}
	return PrepareChatVisionImageSized(ctx, raw, 1920, budget)
}

func PrepareChatVisionImageSized(ctx context.Context, raw []byte, edge, budget int) (string, error) {
	if len(raw) == 0 || len(raw) > sticker.MaxChatImageBytes {
		return "", errors.New("聊天图片须在 20 MiB 以内")
	}
	if budget <= 0 {
		return "", errors.New("本轮图片已达到 8 MiB 视觉预算")
	}
	if bytes.HasPrefix(raw, []byte("RIFF")) {
		w, h, err := webPDimensions(raw)
		if err != nil || !validVisionDimensions(w, h) {
			return "", errors.New("WebP 图片头或尺寸无效")
		}
		// Small WebPs keep their original encoding. Larger previews use the same
		// single decode slot and JPEG budget as every other image, without files.
		if len(raw) > budget || max(w, h) > edge {
			preview, err := webPPreviewFrame(raw)
			if err != nil {
				return "", err
			}
			return compactVisionImage(ctx, preview, edge, min(budget, MaxChatVisionBytes))
		}
		return imageDataURL("image/webp", raw), ctx.Err()
	}
	return compactVisionImage(ctx, raw, edge, min(budget, MaxChatVisionBytes))
}

// Animated WebP previews use only the first frame; the received animation is
// untouched. x/image decodes static VP8/VP8L but does not unwrap ANMF containers.
func webPPreviewFrame(raw []byte) ([]byte, error) {
	bad := errors.New("WebP 动画帧无效")
	for pos := 12; pos+8 <= len(raw); {
		n := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		start := pos + 8
		if n > len(raw)-start || n+(n&1) > len(raw)-start {
			return nil, bad
		}
		if string(raw[pos:pos+4]) == "ANMF" {
			frame := raw[start : start+n]
			if len(frame) < 16 {
				return nil, bad
			}
			pixels := frame[16:]
			alpha := false
			for offset := 0; offset < len(pixels); {
				if len(pixels)-offset < 8 {
					return nil, bad
				}
				length := int(binary.LittleEndian.Uint32(pixels[offset+4 : offset+8]))
				if length+(length&1) > len(pixels)-offset-8 {
					return nil, bad
				}
				alpha = alpha || string(pixels[offset:offset+4]) == "ALPH"
				offset += 8 + length + (length & 1)
			}
			out := make([]byte, 30+len(pixels))
			copy(out, "RIFF")
			binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
			copy(out[8:], "WEBPVP8X")
			binary.LittleEndian.PutUint32(out[16:20], 10)
			if alpha {
				out[20] = 16
			}
			copy(out[24:27], frame[6:9])
			copy(out[27:30], frame[9:12])
			copy(out[30:], pixels)
			w, h, err := webPDimensions(out)
			if err != nil || !validVisionDimensions(w, h) {
				return nil, bad
			}
			return out, nil
		}
		pos = start + n + (n & 1)
	}
	return raw, nil
}

func validVisionDimensions(w, h int) bool {
	return w > 0 && h > 0 && int64(w)*int64(h) <= 48_000_000
}

// StickerVisionData produces a static API preview; the stored animation stays intact.
func StickerVisionData(raw []byte) (string, error) {
	return stickerVisionData(context.Background(), raw)
}

func stickerVisionData(ctx context.Context, raw []byte) (string, error) {
	if len(raw) == 0 || len(raw) > MaxStickerBytes {
		return "", ErrSticker
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || !validVisionDimensions(cfg.Width, cfg.Height) {
		return "", ErrSticker
	}
	if len(raw) <= 1<<20 && max(cfg.Width, cfg.Height) <= 1024 {
		return imageDataURL(http.DetectContentType(raw), raw), ctx.Err()
	}
	return compactVisionImage(ctx, raw, 1024, 1<<20)
}

func compactVisionImage(ctx context.Context, raw []byte, edge, budget int) (string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "jpeg" && format != "png" && format != "gif" && format != "webp") || !validVisionDimensions(cfg.Width, cfg.Height) {
		return "", errors.New("图片格式无效或超过 4800 万像素")
	}
	release, err := acquireImageDecode(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	// image.Decode reads only the first GIF frame, unlike gif.DecodeAll.
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	if max(cfg.Width, cfg.Height) > edge {
		img, err = resizeVisionImage(ctx, img, edge)
		if err != nil {
			return "", err
		}
	}
	for {
		for _, quality := range []int{85, 75, 65} {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			out := cappedImageBuffer{limit: budget}
			if err = jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err == nil {
				return imageDataURL("image/jpeg", out.Bytes()), nil
			}
		}
		edge = min(edge*3/4, max(img.Bounds().Dx(), img.Bounds().Dy())*3/4)
		if edge < 64 {
			return "", errors.New("图片无法压缩至剩余视觉预算")
		}
		img, err = resizeVisionImage(ctx, img, edge)
		if err != nil {
			return "", err
		}
	}
}

// Area averaging for reduction avoids aliasing fine text and GIF line art.
// Each destination pixel integrates its source box; no full-size scratch copy.
func resizeVisionImage(ctx context.Context, src image.Image, edge int) (image.Image, error) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nw := max(1, w*edge/max(w, h))
	nh := max(1, h*edge/max(w, h))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	sx, sy := float64(w)/float64(nw), float64(h)/float64(nh)
	for y := 0; y < nh; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		y0, y1 := float64(y)*sy, float64(y+1)*sy
		for x := 0; x < nw; x++ {
			x0, x1 := float64(x)*sx, float64(x+1)*sx
			var rr, gg, bb float64
			for yy := int(y0); yy < int(math.Ceil(y1)) && yy < h; yy++ {
				wy := math.Min(y1, float64(yy+1)) - math.Max(y0, float64(yy))
				for xx := int(x0); xx < int(math.Ceil(x1)) && xx < w; xx++ {
					weight := wy * (math.Min(x1, float64(xx+1)) - math.Max(x0, float64(xx)))
					r, g, blue, a := visionRGBA(src, xx+b.Min.X, yy+b.Min.Y)
					rr += float64(r+65535-a) * weight
					gg += float64(g+65535-a) * weight
					bb += float64(blue+65535-a) * weight
				}
			}
			area := (x1 - x0) * (y1 - y0) * 257
			dst.SetRGBA(x, y, color.RGBA{uint8(rr/area + .5), uint8(gg/area + .5), uint8(bb/area + .5), 255})
		}
	}
	return dst, nil
}

// Concrete accessors avoid per-pixel interface boxing on large images.
func visionRGBA(src image.Image, x, y int) (r, g, b, a uint32) {
	switch img := src.(type) {
	case *image.NRGBA:
		return img.NRGBAAt(x, y).RGBA()
	case *image.RGBA:
		return img.RGBAAt(x, y).RGBA()
	case *image.NRGBA64:
		return img.NRGBA64At(x, y).RGBA()
	case *image.RGBA64:
		return img.RGBA64At(x, y).RGBA()
	case *image.YCbCr:
		return img.YCbCrAt(x, y).RGBA()
	case *image.Paletted:
		return img.Palette[img.ColorIndexAt(x, y)].RGBA()
	default:
		return src.At(x, y).RGBA()
	}
}

// Parse RIFF chunk lengths before reading VP8/VP8L/VP8X dimensions. Pixels stay
// encoded because Go's standard library intentionally has no WebP decoder.
func webPDimensions(raw []byte) (int, int, error) {
	bad := errors.New("invalid WebP header")
	if len(raw) < 20 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WEBP" || uint64(binary.LittleEndian.Uint32(raw[4:8]))+8 != uint64(len(raw)) {
		return 0, 0, bad
	}
	w, h := 0, 0
	for pos := 12; pos < len(raw); {
		if len(raw)-pos < 8 {
			return 0, 0, bad
		}
		n := uint64(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		start := pos + 8
		if n+(n&1) > uint64(len(raw)-start) {
			return 0, 0, bad
		}
		chunk := raw[start : start+int(n)]
		switch string(raw[pos : pos+4]) {
		case "VP8 ":
			if len(chunk) < 10 || chunk[0]&1 != 0 || !bytes.Equal(chunk[3:6], []byte{0x9d, 1, 0x2a}) {
				return 0, 0, bad
			}
			pixelW, pixelH := int(binary.LittleEndian.Uint16(chunk[6:8])&0x3fff), int(binary.LittleEndian.Uint16(chunk[8:10])&0x3fff)
			if !validVisionDimensions(pixelW, pixelH) {
				return 0, 0, bad
			}
			if w == 0 {
				w, h = pixelW, pixelH
			}
		case "VP8L":
			if len(chunk) < 5 || chunk[0] != 0x2f || chunk[4]&0xe0 != 0 {
				return 0, 0, bad
			}
			v := binary.LittleEndian.Uint32(chunk[1:5])
			pixelW, pixelH := int(v&0x3fff)+1, int((v>>14)&0x3fff)+1
			if !validVisionDimensions(pixelW, pixelH) {
				return 0, 0, bad
			}
			if w == 0 {
				w, h = pixelW, pixelH
			}
		case "VP8X":
			if len(chunk) != 10 {
				return 0, 0, bad
			}
			w = 1 + int(chunk[4]) + int(chunk[5])<<8 + int(chunk[6])<<16
			h = 1 + int(chunk[7]) + int(chunk[8])<<8 + int(chunk[9])<<16
		}
		pos = start + int(n+(n&1))
	}
	if w == 0 || h == 0 {
		return 0, 0, bad
	}
	return w, h, nil
}
