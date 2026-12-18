package qq

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type VideoCard struct {
	Platform, BVID, AID, URL, Title, Author string
	Page                                    int64
}

var videoLink = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.@/-])(?:https?://)?(?:(?:(?:www|m)\.)?bilibili\.com/video/(BV[a-z0-9]{10}|av[0-9]{1,20})|b23\.tv/([a-z0-9_-]{1,64}))/?(?:\?([a-z0-9_=%&.+~-]*))?`)

func videoLinks(text string) []VideoCard {
	var out []VideoCard
	for _, m := range videoLink.FindAllStringSubmatch(text, 8) {
		v := VideoCard{Platform: "bilibili"}
		switch {
		case m[2] != "":
			v.URL = "https://b23.tv/" + m[2]
		case strings.EqualFold(m[1][:2], "bv"):
			v.BVID = "BV" + m[1][2:]
			v.URL = "https://www.bilibili.com/video/" + v.BVID
		default:
			v.AID = m[1][2:]
			v.URL = "https://www.bilibili.com/video/av" + v.AID
		}
		q, _ := url.ParseQuery(m[3])
		if p, err := strconv.ParseInt(q.Get("p"), 10, 32); err == nil && p > 0 {
			v.Page = p
			v.URL += "?p=" + strconv.FormatInt(p, 10)
		}
		out = append(out, v)
	}
	return out
}

func unpackVideoCard(raw string) (VideoCard, bool) {
	var card struct {
		Meta map[string]struct{ QQDocURL, JumpURL, Desc, Title, Author string }
	}
	if len(raw) > 32<<10 || json.Unmarshal([]byte(raw), &card) != nil {
		return VideoCard{}, false
	}
	for _, key := range []string{"detail_1", "news", "detail"} {
		d := card.Meta[key]
		for _, u := range []string{d.QQDocURL, d.JumpURL} {
			if refs := videoLinks(u); len(refs) > 0 {
				v := refs[0]
				v.Title = CleanName(d.Title)
				if v.Title == "" || key == "detail_1" && d.Desc != "" {
					v.Title = CleanName(d.Desc)
				}
				v.Author = CleanName(d.Author)
				return v, true
			}
		}
	}
	return VideoCard{}, false
}

// Persist only the canonical fields. Turns reconstructed from PostgreSQL have
// segments but do not retain the in-memory VideoCards slice.
func ExtractBilibiliVideoRefs(m Message) []VideoCard {
	var out []VideoCard
	seen := map[string]bool{}
	add := func(v VideoCard) {
		key := v.URL
		if key == "" {
			key = v.BVID + ":" + v.AID + ":" + strconv.FormatInt(v.Page, 10)
		}
		if len(out) < 2 && !seen[key] {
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
				add(v)
			}
		}
	}
	for _, v := range videoLinks(m.Text) {
		add(v)
	}
	return out
}
