// Package rsi contains bounded, provider-independent reply assessment policies.
package rsi

import (
	"encoding/json"
	"errors"
	"io"
	"lunarvow/internal/jsonobject"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrAssessment = errors.New("invalid RSI assessment")

type Message struct {
	Role    string `json:"role"`
	Speaker string `json:"speaker,omitempty"`
	Text    string `json:"text"`
}
type Input struct {
	Question string    `json:"question"`
	Reply    string    `json:"reply"`
	Context  []Message `json:"context,omitempty"`
	Signal   string    `json:"signal"`
}
type Scorecard struct {
	Naturalness  int    `json:"naturalness"`
	SocialTiming int    `json:"social_timing"`
	Grounding    int    `json:"grounding"`
	Rhythm       int    `json:"rhythm"`
	Verdict      string `json:"verdict"`
	Scope        string `json:"scope"`
	LessonKey    string `json:"lesson_key"`
	LessonBody   string `json:"lesson_body"`
}

func decode(raw string, out any) error {
	if len(raw) > 8192 {
		return ErrAssessment
	}
	object, err := jsonobject.Extract(raw)
	if err != nil {
		return ErrAssessment
	}
	d := json.NewDecoder(strings.NewReader(object))
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return ErrAssessment
	}
	return nil
}
func clean(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}
func Parse(raw string) (Scorecard, error) {
	var s Scorecard
	if decode(raw, &s) != nil {
		return s, ErrAssessment
	}
	for _, v := range []int{s.Naturalness, s.SocialTiming, s.Grounding, s.Rhythm} {
		if v < 1 || v > 5 {
			return s, ErrAssessment
		}
	}
	if s.Verdict != "good" && s.Verdict != "needs_improvement" {
		return s, ErrAssessment
	}
	if s.Verdict == "good" {
		s.Scope, s.LessonKey, s.LessonBody = "none", "", ""
		return s, nil
	}
	if s.Scope != "none" && s.Scope != "user_procedural" && s.Scope != "global_style" {
		return s, ErrAssessment
	}
	s.LessonKey = clean(s.LessonKey)
	s.LessonBody = clean(s.LessonBody)
	s.LessonKey = clipRunes(s.LessonKey, 32)
	s.LessonBody = clipRunes(s.LessonBody, 120)
	if s.Verdict == "good" && s.Scope != "none" || s.Scope != "none" && (s.LessonKey == "" || s.LessonBody == "") {
		return s, ErrAssessment
	}
	return s, nil
}
func Suppress(raw string) (bool, error) {
	var v struct {
		Verdict string `json:"verdict"`
	}
	if decode(raw, &v) != nil || v.Verdict != "allow" && v.Verdict != "suppress" {
		return false, ErrAssessment
	}
	return v.Verdict == "suppress", nil
}

// Mock advice is a deterministic fixture, never a production rule vocabulary.
const MockAdvice = "没有合适话题或对方未接话时保持沉默，不强行开启对话。"

type StyleInput struct {
	Key     string   `json:"key"`
	Lessons []string `json:"lessons"`
}
type StyleDraft struct {
	Body    string `json:"body"`
	Generic bool   `json:"generic"`
}

var identifier = regexp.MustCompile(`[0-9]{5,}|[[:alnum:]_.+-]+@[[:alnum:].-]+\.[[:alpha:]]{2,}|https?://`)

func ParseStyle(raw string) (StyleDraft, error) {
	var v StyleDraft
	if decode(raw, &v) != nil {
		return v, ErrAssessment
	}
	v.Body = clean(v.Body)
	if v.Generic && (v.Body == "" || utf8.RuneCountInString(v.Body) > 120 || identifier.MatchString(v.Body)) {
		return v, ErrAssessment
	}
	return v, nil
}

type Rule struct {
	Key     string
	Body    string
	State   string
	Support int
	LastHit int64
}

func Top(rules []Rule) []Rule {
	rules = append([]Rule(nil), rules...)
	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].Support != rules[j].Support {
			return rules[i].Support > rules[j].Support
		}
		return rules[i].LastHit > rules[j].LastHit
	})
	out := []Rule{}
	size := 0
	for _, r := range rules {
		body := clean(r.Body)
		if body == "" || utf8.RuneCountInString(body) > 120 || r.Support < 2 {
			continue
		}
		r.Body = body
		n := utf8.RuneCountInString(body)
		if len(out) < 5 && size+n <= 300 {
			out = append(out, r)
			size += n
		}
	}
	return out
}
func Mock(in Input) Scorecard {
	s := Scorecard{Naturalness: 4, SocialTiming: 4, Grounding: 4, Rhythm: 4, Verdict: "good", Scope: "none"}
	if in.Signal == "negative" {
		s.SocialTiming = 2
		s.Verdict = "needs_improvement"
		s.Scope = "global_style"
		s.LessonKey = "social_timing"
		s.LessonBody = MockAdvice
	}
	return s
}

func clipRunes(s string, n int) string { r := []rune(s); return string(r[:min(len(r), n)]) }
