// Package memory implements conservative text normalization and explicit memory intents.
package memory

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

type Intent struct {
	Kind, Key, Value, Group string
	External                bool
}

func Normalize(s string) string { return strings.ToLower(strings.TrimSpace(norm.NFKC.String(s))) }
func Parse(s string) (Intent, bool) {
	s = strings.TrimSpace(s)
	for _, p := range []struct {
		Prefix, Kind string
		External     bool
	}{
		{"允许模型记住", "put", true}, {"允许模型提炼", "extract", true}, {"记住", "put", false}, {"更正记忆", "correct", false}, {"忘记", "forget", false},
		{"分享记忆", "share", false}, {"撤回分享", "unshare", false}, {"查看记忆", "read_fact", false}, {"临时资料", "file", false}, {"查看资料", "read", false}, {"保留资料", "keep", false}, {"删除资料", "delete", false},
	} {
		if !strings.HasPrefix(s, p.Prefix+"：") && !strings.HasPrefix(s, p.Prefix+":") {
			continue
		}
		tail := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(s, p.Prefix), "："), ":"))
		key, value, _ := strings.Cut(tail, "=")
		i := Intent{Kind: p.Kind, Key: Normalize(key), Value: strings.TrimSpace(value), External: p.External}
		if p.Kind == "share" {
			i.Group = i.Value
		}
		if p.Kind == "file" {
			i.Key = strings.TrimSpace(key)
		}
		if p.Kind == "extract" {
			i.Value = tail
		}
		return i, true
	}
	return Intent{}, false
}

type Fact struct {
	ID, Revision int64
	Key, Body    string
	Weight       int
}
type ranked struct {
	Fact
	score int
}

func Rank(query string, candidates []Fact, limit int) []Fact {
	q := Normalize(query)
	qt := terms(q)
	var scored []ranked
	for _, f := range candidates {
		key, body := Normalize(f.Key), Normalize(f.Body)
		score := f.Weight
		if key != "" && strings.Contains(q, key) {
			score += 28
		}
		if body != "" && strings.Contains(q, body) {
			score += 35
		}
		for k := range terms(key + " " + body) {
			if qt[k] {
				score += 3
			}
		}
		for _, a := range aliases {
			if sameTopic(a, q) && sameTopic(a, key) {
				score += 24
			}
		}
		if score > 0 {
			scored = append(scored, ranked{f, score})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })
	out := make([]Fact, 0, limit)
	for _, s := range scored {
		if len(out) == limit {
			break
		}
		out = append(out, s.Fact)
	}
	return out
}

var aliases = [][]string{{"偏好", "喜欢", "爱好", "兴趣", "最爱", "口味"}, {"称呼", "名字", "怎么叫", "怎么称呼"}, {"版本", "发布", "发行版"}, {"日期", "时间", "哪天", "何时"}}

func sameTopic(a []string, s string) bool {
	for _, x := range a {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

// TopicTerms reuses the local text tokenizer but excludes common turns of phrase.
// The caller still needs an unambiguous match in the current group.
func TopicTerms(s string) map[string]bool {
	out := terms(Normalize(s))
	for _, word := range []string{
		"一下", "一个", "这个", "那个", "什么", "怎么", "怎样", "可以", "能不", "不能",
		"请问", "问一", "帮我", "刚才", "之前", "现在", "觉得", "你觉", "是不", "不是",
		"后来", "然后", "还有", "看一", "就是", "好像", "说的",
		"好吗", "知道", "谢谢", "哈哈", "补充", "更正", "hello", "thanks", "please",
	} {
		delete(out, word)
	}
	for word := range out {
		if word[0] < utf8.RuneSelf && (len(word) < 4 || !strings.ContainsAny(word, "abcdefghijklmnopqrstuvwxyz")) {
			delete(out, word)
		}
	}
	return out
}

func terms(s string) map[string]bool {
	out := map[string]bool{}
	var previous rune
	var token strings.Builder
	flush := func() {
		if token.Len() > 1 {
			out[token.String()] = true
		}
		token.Reset()
	}
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			flush()
			if previous != 0 {
				out[string([]rune{previous, r})] = true
			}
			previous = r
			continue
		}
		previous = 0
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-+#", r)) {
			token.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}
func Bound(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Extract only first-person, explicit preferences. These candidates remain local-only.
func Extract(s string) (string, string, bool) {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, "?？") || strings.Contains(s, "什么") {
		return "", "", false
	}
	key, prefix := "偏好", "我喜欢"
	if strings.HasPrefix(s, "我不喜欢") {
		prefix = "我不喜欢"
	}
	if !strings.HasPrefix(s, prefix) {
		return "", "", false
	}
	value := strings.Trim(strings.TrimSpace(strings.TrimPrefix(s, prefix)), "。！!?？")
	if len([]rune(value)) < 2 || len([]rune(value)) > 24 ||
		strings.ContainsAny(value, "：:，,。！？?\n\r@0123456789/") {
		return "", "", false
	}
	if prefix == "我不喜欢" {
		value = "不喜欢" + value
	}
	return key, value, true
}
