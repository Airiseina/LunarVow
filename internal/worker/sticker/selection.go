// Package sticker handles media intent and open vocabulary vision labels.
package sticker

import (
	"encoding/json"
	"errors"
	"lunarvow/internal/prompt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"lunarvow/internal/jsonobject"
)

const VisionPrompt = prompt.Vision

type Vision struct {
	IsMeme      bool     `json:"is_meme"`
	Tags        []string `json:"tags"`
	Description string   `json:"description"`
	TasteScore  int      `json:"taste_score"`
	TasteReason string   `json:"taste_reason"`
}

func ParseVision(raw string) (Vision, error) {
	var result Vision
	object, err := jsonobject.Extract(raw)
	if err != nil {
		return result, err
	}
	var required struct {
		IsMeme *bool `json:"is_meme"`
	}
	if json.Unmarshal([]byte(object), &required) != nil || required.IsMeme == nil || json.Unmarshal([]byte(object), &result) != nil {
		return result, errors.New("invalid sticker vision JSON")
	}
	result.Tags = ParseTags(strings.Join(result.Tags, " "))
	if result.IsMeme && len(result.Tags) == 0 {
		return result, errors.New("missing sticker tags")
	}
	result.Description = Bound(result.Description, 500)
	if result.TasteScore < 1 || result.TasteScore > 10 {
		result.TasteScore = 0
	}
	result.TasteReason = Bound(result.TasteReason, 60)
	return result, nil
}
func Bound(raw string, limit int) string {
	raw = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, raw)
	runes := []rune(strings.TrimSpace(raw))
	return string(runes[:min(limit, len(runes))])
}
func ParseTags(raw string) []string {
	tags := []string{}
	seen := map[string]bool{}
	for _, word := range strings.FieldsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == '，' || r == '、' }) {
		word = Bound(word, 64)
		if word != "" && !seen[word] {
			seen[word] = true
			tags = append(tags, word)
		}
		if len(tags) == 16 {
			break
		}
	}
	return tags
}
func ValidTag(raw string) bool { return utf8.ValidString(raw) && len(ParseTags(raw)) > 0 }

var intent = regexp.MustCompile(`(?i)\[\[\s*sticker\s*[:：]\s*([^\]\r\n]*?)\s*\]\]`)
var intentStart = regexp.MustCompile(`(?i)\[\[\s*sticker\s*[:：]`)

func ExtractIntent(reply string) (text, query string) {
	for _, match := range intent.FindAllStringSubmatch(reply, -1) {
		query = Bound(match[1], 160)
	}
	text = intent.ReplaceAllString(reply, "")
	// A cut-off completion must never expose the internal marker to a friend.
	if pos := intentStart.FindStringIndex(text); pos != nil {
		text = text[:pos[0]]
	}
	return strings.TrimSpace(text), query
}
func Requested(text string) bool {
	for _, phrase := range []string{"表情包", "发个表情", "发张表情", "来个表情", "来张图", "发张图", "发表情"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}
