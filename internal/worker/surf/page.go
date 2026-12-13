package surf

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"golang.org/x/net/html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Page struct {
	Text        string
	Images      []string
	PublishedAt *time.Time
}

func Extract(raw []byte) string { return ExtractPage(raw, "").Text }
func ExtractPage(raw []byte, base string) Page {
	p := Page{Images: []string{}}
	z := html.NewTokenizer(bytes.NewReader(raw[:min(len(raw), 256<<10)]))
	var text strings.Builder
	skip := 0
	ld := false
	var structured strings.Builder
	add := func(src string) {
		if len(p.Images) >= 6 {
			return
		}
		ref, e := url.Parse(strings.TrimSpace(src))
		if e != nil {
			return
		}
		root, e := url.Parse(base)
		if e != nil {
			return
		}
		ref = root.ResolveReference(ref)
		if !publicURL(ref.String()) {
			return
		}
		if ip, e := netip.ParseAddr(ref.Hostname()); e == nil && !PublicIP(ip) {
			return
		}
		path := strings.ToLower(ref.Path)
		if strings.HasSuffix(path, ".svg") || strings.Contains(path, "favicon") || strings.Contains(path, "logo") {
			return
		}
		for _, img := range p.Images {
			if img == ref.String() {
				return
			}
		}
		p.Images = append(p.Images, ref.String())
	}
	published := func(v string) {
		if p.PublishedAt != nil {
			return
		}
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05-0700", "2006-01-02 15:04:05", "2006-01-02"} {
			if t, e := time.ParseInLocation(layout, v, time.FixedZone("Asia/Shanghai", 8*3600)); e == nil {
				p.PublishedAt = &t
				return
			}
		}
	}
	var dates func(any)
	dates = func(v any) {
		switch obj := v.(type) {
		case map[string]any:
			if d, ok := obj["datePublished"].(string); ok {
				published(d)
			}
			for _, item := range obj {
				dates(item)
			}
		case []any:
			for _, item := range obj {
				dates(item)
			}
		}
	}
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		token := z.Token()
		attrs := map[string]string{}
		for _, a := range token.Attr {
			attrs[a.Key] = a.Val
		}
		switch kind {
		case html.StartTagToken, html.SelfClosingTagToken:
			switch token.Data {
			case "script", "style", "noscript":
				if kind != html.StartTagToken {
					z.NextIsNotRawText()
					break
				}
				skip++
				if token.Data == "script" && attrs["type"] == "application/ld+json" {
					ld = true
					structured.Reset()
				}
			case "meta":
				key := strings.ToLower(attrs["property"])
				if key == "" {
					key = strings.ToLower(attrs["name"])
				}
				switch key {
				case "og:image", "twitter:image":
					add(attrs["content"])
				case "article:published_time", "pubdate":
					published(attrs["content"])
				}
			case "time":
				published(attrs["datetime"])
			case "img":
				if skip == 0 {
					w, _ := strconv.Atoi(attrs["width"])
					h, _ := strconv.Atoi(attrs["height"])
					if w == 1 || h == 1 {
						continue
					}
					src := attrs["data-src"]
					if src == "" {
						src = attrs["src"]
					}
					add(src)
				}
			}
		case html.EndTagToken:
			if token.Data == "script" && ld {
				var v any
				if json.Unmarshal([]byte(structured.String()), &v) == nil {
					dates(v)
				}
				ld = false
			}
			if (token.Data == "script" || token.Data == "style" || token.Data == "noscript") && skip > 0 {
				skip--
			}
		case html.TextToken:
			if ld {
				structured.WriteString(token.Data)
			}
			if skip == 0 && text.Len() < 16000 {
				text.WriteString(token.Data)
				text.WriteByte(' ')
			}
		}
	}
	runes := []rune(strings.Join(strings.Fields(text.String()), " "))
	p.Text = string(runes[:min(700, len(runes))])
	return p
}

// DownloadImage validates avatar dimensions while preserving original animation bytes.
func DownloadImage(ctx context.Context, raw string) ([]byte, error) {
	data, e := downloadRawImage(ctx, raw, "", 2<<20)
	if e != nil {
		return nil, e
	}
	if e = ValidateAvatarImage(data); e != nil {
		return nil, e
	}
	return data, nil
}

// DownloadMedia downloads a public image suitable for stickers or avatars while preserving GIF/WebP bytes.
func DownloadMedia(ctx context.Context, raw, referer string) ([]byte, error) {
	return DownloadMediaWithLimit(ctx, raw, referer, 4<<20)
}

func DownloadMediaWithLimit(ctx context.Context, raw, referer string, limit int64) ([]byte, error) {
	if limit <= 0 || limit == 1<<63-1 {
		return nil, errors.New("invalid image limit")
	}
	data, e := downloadRawImage(ctx, raw, referer, limit)
	if e != nil {
		return nil, e
	}
	if e = validateMediaImage(data, limit); e != nil {
		return nil, e
	}
	return data, nil
}

func downloadRawImage(ctx context.Context, raw, referer string, maxBytes int64) ([]byte, error) {
	if !publicURL(raw) {
		return nil, errors.New("invalid image URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client, tr := publicClient()
	defer tr.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if e != nil {
		return nil, e
	}
	if referer == "" {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			referer = u.Scheme + "://" + u.Host + "/"
		}
	}
	setBrowserHeaders(req, "image/avif,image/webp,image/apng,image/gif,image/*,*/*;q=0.8", referer)
	resp, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("http " + resp.Status)
	}
	if resp.ContentLength > maxBytes {
		return nil, errors.New("image too large")
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if e != nil {
		return nil, e
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("image too large")
	}
	return data, nil
}

func ValidateMediaImage(data []byte) error {
	return validateMediaImage(data, 4<<20)
}

func validateMediaImage(data []byte, limit int64) error {
	if int64(len(data)) > limit {
		return errors.New("image too large")
	}
	switch http.DetectContentType(data) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return errors.New("unsupported image")
	}
	var cfg image.Config
	var e error
	if http.DetectContentType(data) == "image/webp" {
		cfg, e = webpConfig(data)
	} else {
		cfg, _, e = image.DecodeConfig(bytes.NewReader(data))
	}
	if e != nil {
		return e
	}
	if min(cfg.Width, cfg.Height) < 64 || float64(max(cfg.Width, cfg.Height))/float64(min(cfg.Width, cfg.Height)) > 3.5 {
		return errors.New("unsuitable media dimensions")
	}
	return nil
}
func ValidateAvatarImage(data []byte) error {
	if len(data) > 2<<20 {
		return errors.New("image too large")
	}
	switch http.DetectContentType(data) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return errors.New("unsupported image")
	}
	var cfg image.Config
	var e error
	if http.DetectContentType(data) == "image/webp" {
		cfg, e = webpConfig(data)
	} else {
		cfg, _, e = image.DecodeConfig(bytes.NewReader(data))
	}
	if e != nil {
		return e
	}
	if min(cfg.Width, cfg.Height) < 128 || float64(max(cfg.Width, cfg.Height))/float64(min(cfg.Width, cfg.Height)) > 2.2 {
		return errors.New("unsuitable avatar dimensions")
	}
	return nil
}

// WebP stores canvas dimensions in its RIFF header; decoding pixels is unnecessary.
func webpConfig(data []byte) (image.Config, error) {
	for pos := 12; pos+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		start := pos + 8
		if size < 0 || size > len(data)-start {
			break
		}
		b := data[start : start+size]
		switch string(data[pos : pos+4]) {
		case "VP8X":
			if len(b) >= 10 {
				return image.Config{Width: 1 + int(b[4]) + int(b[5])<<8 + int(b[6])<<16, Height: 1 + int(b[7]) + int(b[8])<<8 + int(b[9])<<16}, nil
			}
		case "VP8 ":
			if len(b) >= 10 && bytes.Equal(b[3:6], []byte{0x9d, 0x01, 0x2a}) {
				return image.Config{Width: int(binary.LittleEndian.Uint16(b[6:8]) & 0x3fff), Height: int(binary.LittleEndian.Uint16(b[8:10]) & 0x3fff)}, nil
			}
		case "VP8L":
			if len(b) >= 5 && b[0] == 0x2f {
				bits := binary.LittleEndian.Uint32(b[1:5])
				return image.Config{Width: 1 + int(bits&0x3fff), Height: 1 + int((bits>>14)&0x3fff)}, nil
			}
		}
		pos = start + size + (size & 1)
	}
	return image.Config{}, errors.New("invalid WebP dimensions")
}
