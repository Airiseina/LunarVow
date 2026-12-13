package sticker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/qq"
)

const MaxBytes = 10 << 20
const MaxChatImageBytes = 20 << 20

// Classification uses protocol and local evidence, never a model call.
func ClassifySegment(seg qq.Segment) string {
	if seg.Type == "face" || seg.Type == "mface" || (seg.Type == "image" &&
		(seg.Data["sub_type"] == "1" || seg.Data["emoji_id"] != "" || seg.Data["emoji_package_id"] != "" || strings.Contains(seg.Data["summary"], "表情"))) {
		return "sticker"
	}
	return "photo"
}

func ClassifyMedia(seg qq.Segment, raw []byte, knownSticker bool) string {
	if ClassifySegment(seg) == "sticker" || knownSticker || bytes.HasPrefix(raw, []byte("GIF87a")) || bytes.HasPrefix(raw, []byte("GIF89a")) {
		return "sticker"
	}
	return "photo"
}

// Preview is separate from Reference: a mall sticker's preview is readable,
// while its replay contract remains the original mface protocol reference.
func Preview(seg qq.Segment) (qq.Segment, bool) {
	if seg.Type == "mface" || seg.Type == "image" {
		if endpoint := cdn(seg.Data["url"]); endpoint != "" {
			return qq.Segment{Type: "image", Data: map[string]string{"url": endpoint}}, true
		}
	}
	_, ref := Reference(seg)
	return ref, ref.Type == "image"
}

func MediaLabel(kind, summary string) string {
	if kind != "sticker" {
		return "[图片]"
	}
	summary = strings.Trim(strings.TrimSpace(summary), "[]【】")
	if summary == "" || summary == "表情" || summary == "动画表情" {
		return "[表情包]"
	}
	return "[表情包（" + Bound(summary, 40) + "）]"
}

var imageFile = regexp.MustCompile(`(?i)^([0-9a-f]{32}(\.(png|jpe?g|gif|webp|image))?|NapCatOneBot-[a-z0-9_=-]{1,400})$`)
var token = regexp.MustCompile(`^[A-Za-z0-9_+=/-]{1,160}$`)

func cdn(raw string) string {
	if len(raw) > 4096 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" || u.Path == "" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	official := false
	for _, domain := range []string{"qq.com", "qq.com.cn", "qpic.cn", "gtimg.cn"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			official = true
			break
		}
	}
	if !official {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

// Reference keeps only fields that QQ can resolve or replay. Local paths and
// arbitrary URLs are never accepted as image sources.
func Reference(in qq.Segment) (key string, ref qq.Segment) {
	d := in.Data
	if in.Type == "face" {
		id, err := strconv.ParseUint(d["id"], 10, 32)
		if err == nil && strconv.FormatUint(id, 10) == d["id"] {
			return "face:" + d["id"], qq.Segment{Type: "face", Data: map[string]string{"id": d["id"]}}
		}
	}
	if (in.Type == "mface" || in.Type == "image") && qq.ID(d["emoji_package_id"]).Positive() && token.MatchString(d["emoji_id"]) && token.MatchString(d["key"]) {
		return "mface:" + d["emoji_package_id"] + ":" + d["emoji_id"], qq.Segment{Type: "mface", Data: map[string]string{"emoji_package_id": d["emoji_package_id"], "emoji_id": d["emoji_id"], "key": d["key"], "summary": "[表情]"}}
	}
	if in.Type == "image" {
		data := map[string]string{}
		file := d["file"]
		if !imageFile.MatchString(file) {
			file = d["file_id"]
		}
		id := ""
		if imageFile.MatchString(file) {
			data["file"] = file
			id = file
		}
		if endpoint := cdn(d["url"]); endpoint != "" {
			data["url"] = endpoint
			if id == "" {
				u, _ := url.Parse(endpoint)
				q := u.Query()
				q.Del("rkey")
				u.RawQuery = q.Encode()
				id = u.String()
			}
		}
		if id != "" {
			sum := sha256.Sum256([]byte(id))
			return "qqimg:" + hex.EncodeToString(sum[:]), qq.Segment{Type: "image", Data: data}
		}
	}
	return "", qq.Segment{}
}

func Download(ctx context.Context, client *http.Client, ref qq.Segment, resolve func(context.Context, string) (string, error)) ([]byte, error) {
	return DownloadWithLimit(ctx, client, ref, resolve, MaxBytes)
}

func DownloadWithLimit(ctx context.Context, client *http.Client, ref qq.Segment, resolve func(context.Context, string) (string, error), limit int64) ([]byte, error) {
	if limit <= 0 || limit == 1<<63-1 {
		return nil, errors.New("invalid QQ image limit")
	}
	endpoint := cdn(ref.Data["url"])
	if endpoint == "" && imageFile.MatchString(ref.Data["file"]) && resolve != nil {
		raw, err := resolve(ctx, ref.Data["file"])
		if err != nil {
			return nil, err
		}
		endpoint = cdn(raw)
	}
	if endpoint == "" {
		return nil, errors.New("missing QQ image source")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	// Never forward a signed QQ URL to a redirect target.
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	transport, ok := c.Transport.(*http.Transport)
	if c.Transport == nil {
		transport = http.DefaultTransport.(*http.Transport)
		ok = true
	}
	if ok {
		safe := transport.Clone()
		safe.Proxy = nil
		safe.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range addresses {
				ip = ip.Unmap()
				if !publicIP(ip) {
					return nil, errors.New("non-public QQ image address")
				}
			}
			dialer := net.Dialer{Timeout: 8 * time.Second}
			for _, ip := range addresses {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
			}
			return nil, errors.New("QQ image host unavailable")
		}
		c.Transport = safe
		defer safe.CloseIdleConnections()
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, errors.New("QQ image unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > limit || strings.HasPrefix(res.Header.Get("Content-Type"), "text/") {
		return nil, errors.New("invalid QQ image")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(body) == 0 || int64(len(body)) > limit {
		return nil, errors.New("invalid QQ image size")
	}
	return body, nil
}

func publicIP(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(ip.Unmap())
}
