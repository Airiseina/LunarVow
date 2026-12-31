package qq

import (
	"cmp"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// VideoShare holds only data for a locally selected outbound video.
// Text is also the readable history and fallback for clients without Ark.
type VideoShare struct {
	Title  string `json:"title"`
	Note   string `json:"note"`
	URL    string `json:"url"`
	PicURL string `json:"pic_url,omitempty"`
}

func (v VideoShare) Text() string {
	if v.Note == "" {
		return strings.TrimSpace(v.Title + "\n" + v.URL)
	}
	return strings.TrimSpace(v.Title + "\n" + v.Note + "\n" + v.URL)
}

const DefaultBilibiliIcon = "https://miniapp.gtimg.cn/public/appicon/51f90239b78a2e4994c11215f4c4ba15_200.jpg"

// NormalizeVideoPic accepts the URL forms used by Bilibili's CDN.
func NormalizeVideoPic(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

func cardLine(s string, limit int) string {
	words := strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	r := []rune(strings.Join(words, " "))
	return strings.TrimSpace(string(r[:min(limit, len(r))]))
}

// ArkParams uses the Bilibili mini-app route and a separate browser URL.
func (v VideoShare) ArkParams() map[string]any {
	refs := videoLinks(v.URL)
	if len(refs) == 0 {
		return nil
	}
	ref := refs[0]
	path := "pages/video/video?"
	switch {
	case ref.BVID != "":
		path += "bvid=" + ref.BVID
	case ref.AID != "":
		path += "aid=" + ref.AID
	default:
		return nil
	}
	if ref.Page > 1 {
		path += "&p=" + strconv.FormatInt(ref.Page, 10)
	}
	return map[string]any{
		"type": "bili", "jumpUrl": path, "webUrl": ref.URL,
		"title":  cmp.Or(cardLine(v.Title, 80), "哔哩哔哩视频"),
		"desc":   cmp.Or(cardLine(v.Note, 120), "点击观看视频"),
		"picUrl": cmp.Or(NormalizeVideoPic(v.PicURL), DefaultBilibiliIcon),
	}
}

type VideoCard struct {
	Platform, BVID, AID, URL, Title, Author, PicURL string
	Page                                            int64
}

var videoLink = regexp.MustCompile(`(?i)(^|[^a-z0-9_.@/-])(?:https?://)?(?:(?:(?:www|m)\.)?bilibili\.com/video/(BV[a-z0-9]{10}|av[0-9]{1,20})|b23\.tv/([a-z0-9_-]{1,64}))/?(?:\?([a-z0-9_=%&.+~-]*))?`)

// WithoutVideoLinks preserves the delimiter consumed by videoLink.
func WithoutVideoLinks(text string) string {
	text = videoLink.ReplaceAllString(text, "$1")
	return strings.TrimSpace(strings.NewReplacer("[分享了哔哩哔哩视频]", "", "[视频]", "").Replace(text))
}

func videoLinks(text string) []VideoCard {
	var out []VideoCard
	for _, m := range videoLink.FindAllStringSubmatch(text, 8) {
		v := VideoCard{Platform: "bilibili"}
		switch {
		case m[3] != "":
			v.URL = "https://b23.tv/" + m[3]
		case strings.EqualFold(m[2][:2], "bv"):
			v.BVID = "BV" + m[2][2:]
			v.URL = "https://www.bilibili.com/video/" + v.BVID
		default:
			v.AID = m[2][2:]
			v.URL = "https://www.bilibili.com/video/av" + v.AID
		}
		q, _ := url.ParseQuery(m[4])
		if p, err := strconv.ParseInt(q.Get("p"), 10, 32); err == nil && p > 0 {
			v.Page = p
			v.URL += "?p=" + strconv.FormatInt(p, 10)
		}
		out = append(out, v)
	}
	return out
}

// ParseVideoLink handles both public links and QQ mini-app routes.
func ParseVideoLink(raw string) (VideoCard, bool) {
	if refs := videoLinks(raw); len(refs) > 0 {
		return refs[0], true
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.IsAbs() || u.Host != "" {
		return VideoCard{}, false
	}
	path := strings.TrimPrefix(u.Path, "/")
	if path != "pages/video/video" && path != "pages/video/video.html" {
		return VideoCard{}, false
	}
	q := u.Query()
	for _, id := range []string{q.Get("bvid"), "av" + q.Get("aid")} {
		if videoID.MatchString(id) {
			return videoLinks("https://www.bilibili.com/video/" + id + "?p=" + url.QueryEscape(q.Get("p")))[0], true
		}
	}
	return VideoCard{}, false
}

var videoID = regexp.MustCompile(`(?i)^(BV[a-z0-9]{10}|av[0-9]{1,20})$`)

func unpackVideoCard(raw string) (VideoCard, bool) {
	var card struct {
		Meta map[string]struct{ QQDocURL, JumpURL, URL, WebURL, Path, Desc, Title, Author, Preview, Pic string }
	}
	if len(raw) > 32<<10 || json.Unmarshal([]byte(raw), &card) != nil {
		return VideoCard{}, false
	}
	var best VideoCard
	bestRank := 0
	for _, key := range []string{"detail_1", "news", "detail"} {
		d := card.Meta[key]
		for _, rawURL := range []string{d.QQDocURL, d.JumpURL, d.URL, d.WebURL, d.Path} {
			v, ok := ParseVideoLink(rawURL)
			if !ok {
				continue
			}
			rank := 1
			if v.BVID != "" || v.AID != "" {
				rank += 2
			}
			if v.Page > 0 {
				rank++
			}
			if rank <= bestRank {
				continue
			}
			v.Title = cardLine(d.Title, 80)
			if desc := cardLine(d.Desc, 80); desc != "" && (v.Title == "" || key == "detail_1" && (v.Title == "哔哩哔哩" || v.Title == "哔哩哔哩视频" || strings.EqualFold(v.Title, "bilibili"))) {
				v.Title = desc
			}
			v.Author = CleanName(d.Author)
			v.PicURL = cmp.Or(NormalizeVideoPic(d.Preview), NormalizeVideoPic(d.Pic))
			best, bestRank = v, rank
		}
	}
	return best, bestRank != 0
}

const maxVideoRefs = 3

func (v VideoCard) key() string {
	id := v.URL
	if v.BVID != "" {
		id = v.BVID
	} else if v.AID != "" {
		id = "av" + v.AID
	} else {
		id, _, _ = strings.Cut(id, "?")
	}
	return id + ":" + strconv.FormatInt(max(1, v.Page), 10)
}

// Persist only the canonical fields. Turns reconstructed from PostgreSQL have
// segments but do not retain the in-memory VideoCards slice.
func ExtractBilibiliVideoRefs(m Message) []VideoCard {
	var out []VideoCard
	seen := map[string]bool{}
	add := func(v VideoCard) {
		key := v.key()
		if len(out) < maxVideoRefs && !seen[key] {
			seen[key] = true
			out = append(out, v)
		}
	}
	for _, v := range m.VideoCards {
		add(v)
	}
	for _, seg := range m.Segments {
		if seg.Type == "bilibili_video" {
			if refs := videoLinks(seg.Data["url"]); len(refs) > 0 {
				v := refs[0]
				v.Title = seg.Data["title"]
				v.Author = seg.Data["author"]
				v.PicURL = NormalizeVideoPic(seg.Data["pic_url"])
				add(v)
			}
		}
	}
	for _, v := range videoLinks(m.Text) {
		add(v)
	}
	return out
}
