package store

import (
	"net/netip"
	"net/url"
	"strings"

	"lunarvow/internal/worker/surf"
)

// PublicFeedURL validates a link for public context, without performing network IO.
func PublicFeedURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Hostname() == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, e := netip.ParseAddr(host); e == nil {
		return surf.PublicIP(ip)
	}
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c > 127) {
				return false
			}
		}
	}
	return host != "localhost"
}

func CanonicalFeedURL(raw string) string {
	if !PublicFeedURL(raw) {
		return ""
	}
	u, _ := url.Parse(strings.TrimSpace(raw))
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	u.RawFragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	q := u.Query()
	for k := range q {
		low := strings.ToLower(k)
		if strings.HasPrefix(low, "utm_") {
			q.Del(k)
			continue
		}
		switch low {
		case "spm", "from", "fbclid", "gclid", "ref", "share_source", "share_medium", "igshid", "mc_cid", "mc_eid":
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	u.ForceQuery = false
	return u.String()
}
