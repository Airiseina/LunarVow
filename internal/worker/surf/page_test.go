package surf

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"
)

func TestPageExtractsBoundedImagesAndPublicationTime(t *testing.T) {
	html := `<meta property="article:published_time" content="2023-10-01T12:30:00+08:00"><meta property="og:image" content="/cover.jpg"><meta name="twitter:image" content="https://img.example/a.png"><img src="/logo.png"><img src="/pixel.gif" width="1"><img src="data:image/png;base64,abc"><img src="http://127.0.0.1/a.png"><img src="/tiny.jpg" width="1"><img data-src="/art.gif"><p>公开正文</p><script>secret</script>`
	for i := 0; i < 10; i++ {
		html += `<img src="/` + strings.Repeat("x", i+1) + `.jpg">`
	}
	p := ExtractPage([]byte(html), "https://example.org/story")
	if len(p.Images) != 6 || p.Images[0] != "https://example.org/cover.jpg" || p.Images[2] != "https://example.org/art.gif" || p.PublishedAt == nil || p.PublishedAt.Year() != 2023 || strings.Contains(p.Text, "secret") {
		t.Fatal(p)
	}
	for _, v := range []string{`<time datetime="2020-01-02"></time>`, `<meta name="pubdate" content="2020-01-02">`, `<script type="application/ld+json">{"@graph":[{"datePublished":"2020-01-02"}]}</script>`} {
		if p := ExtractPage([]byte(v), "https://example.org"); p.PublishedAt == nil || p.PublishedAt.Year() != 2020 {
			t.Fatal(p)
		}
	}
	// Metadata after a long body is still parsed during the same bounded tokenizer pass.
	p = ExtractPage([]byte(strings.Repeat("正文", 9000)+`<time datetime="2021-01-01"></time>`), "https://example.org")
	if p.PublishedAt == nil || len([]rune(p.Text)) != 700 {
		t.Fatal(p)
	}
}
func TestAvatarImagePreservesAnimationAndRejectsBanners(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	frame := image.NewPaletted(image.Rect(0, 0, 128, 128), palette)
	var b bytes.Buffer
	if e := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{5, 5}}); e != nil {
		t.Fatal(e)
	}
	original := bytes.Clone(b.Bytes())
	if e := ValidateAvatarImage(b.Bytes()); e != nil || !bytes.Equal(original, b.Bytes()) {
		t.Fatal(e)
	}
	for _, r := range []image.Rectangle{image.Rect(0, 0, 64, 128), image.Rect(0, 0, 1000, 128)} {
		b.Reset()
		_ = png.Encode(&b, image.NewGray(r))
		if ValidateAvatarImage(b.Bytes()) == nil {
			t.Fatal(r)
		}
	}
	data := make([]byte, 30)
	copy(data, "RIFF")
	copy(data[8:], "WEBPVP8X")
	binary.LittleEndian.PutUint32(data[16:], 10)
	data[24] = 127
	data[27] = 127
	if e := ValidateAvatarImage(data); e != nil {
		t.Fatal(e)
	}
}

func TestSelfClosingRawTagsAndPixelArtDoNotDisappear(t *testing.T) {
	for _, tag := range []string{`<script/>`, `<style/>`, `<noscript/>`, `<script type="application/ld+json"/>`} {
		page := ExtractPage([]byte(tag+`<p>后面的正文</p><img src="/pixel-art.png">`), "https://example.com")
		if page.Text != "后面的正文" || len(page.Images) != 1 || page.Images[0] != "https://example.com/pixel-art.png" {
			t.Fatal(tag, page)
		}
	}
}
