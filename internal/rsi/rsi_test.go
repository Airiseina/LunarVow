package rsi

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestScorecardContract(t *testing.T) {
	good := Mock(Input{Signal: "negative"})
	good.Scope = "user_procedural"
	good.LessonBody = "先听完\n再回应"
	good.LessonKey = "交流节奏"
	raw, _ := json.Marshal(good)
	for _, output := range []string{string(raw), "<think>分析完成</think>\n```json\n" + string(raw) + "\n```", string(raw) + ` {}`} {
		parsed, err := Parse(output)
		if err != nil || parsed.LessonBody != "先听完再回应" {
			t.Fatal(parsed, err)
		}
	}
	for _, mutate := range []func(*Scorecard){func(s *Scorecard) { s.Naturalness = 0 }, func(s *Scorecard) { s.Rhythm = 6 }, func(s *Scorecard) { s.Verdict = "suppress" }, func(s *Scorecard) { s.Scope = "public" }} {
		s := good
		mutate(&s)
		raw, _ := json.Marshal(s)
		if _, err := Parse(string(raw)); err == nil {
			t.Fatal("invalid scorecard accepted", s)
		}
	}
	for _, raw := range []string{`{}`, `null`, `{"naturalness":1.5}`, `{"verdict":"good","extra":1}`} {
		if _, err := Parse(raw); err == nil {
			t.Fatal(raw)
		}
	}
	if suppress, err := Suppress(`{"verdict":"suppress"}`); err != nil || !suppress {
		t.Fatal(err)
	}
	if suppress, err := Suppress(`{"verdict":"unknown"}`); err == nil || suppress {
		t.Fatal("invalid quick verdict")
	}
}

func TestTolerantAssessmentStripsThinkingAndNormalizesGood(t *testing.T) {
	raw := `<analysis>{"verdict":"bad"}</analysis><think>reasoning</think>` + "```json\n" + `{"naturalness":5,"social_timing":4,"grounding":5,"rhythm":4,"verdict":"good","scope":"global_style","lesson_key":"ignored","lesson_body":"ignored","explanation":"extra"}` + "\n```"
	card, err := Parse(raw)
	if err != nil || card.Scope != "none" || card.LessonKey != "" || card.LessonBody != "" {
		t.Fatal(card, err)
	}
	s := Mock(Input{Signal: "negative"})
	s.LessonKey = strings.Repeat("键", 60)
	s.LessonBody = strings.Repeat("文", 150)
	b, _ := json.Marshal(s)
	card, err = Parse(string(b))
	if err != nil || utf8.RuneCountInString(card.LessonKey) != 32 || utf8.RuneCountInString(card.LessonBody) != 120 {
		t.Fatal(card, err)
	}
}
func TestGlobalRulesKeepSpecificAdviceAndBoundCapacity(t *testing.T) {
	var rules []Rule
	for _, key := range []string{"反问收尾", "情绪复述", "连续感叹", "角色扮演", "机械分段", "过度赞美"} {
		rules = append(rules, Rule{Key: key, Body: strings.Repeat("具体的风格改进", 8), Support: 3})
	}
	rules = append(rules, Rule{Key: "unsupported", Body: "只有一份证据", Support: 1})
	out := Top(rules)
	if len(out) > 5 || len(out) == 0 {
		t.Fatal(out)
	}
	n := 0
	for _, r := range out {
		if !strings.Contains(r.Body, "具体的风格改进") {
			t.Fatal("advice overwritten")
		}
		n += utf8.RuneCountInString(r.Body)
	}
	if n > 300 {
		t.Fatal(n)
	}
}

func TestStyleProjectionRejectsIdentifiersWithoutBanningOrdinaryWords(t *testing.T) {
	for _, body := range []string{"QQ12345678的好友要短句", "给test@example.org少写客套话", "看https://example.org再聊天"} {
		raw, _ := json.Marshal(StyleDraft{Body: body, Generic: true})
		if _, err := ParseStyle(string(raw)); err == nil {
			t.Fatal("identifier in global style", body)
		}
	}
	for _, body := range []string{"对方说救命时先理解语境，不要每次都复述情绪", "涉及密码学的话题也用简短句子自然聊天"} {
		raw, _ := json.Marshal(StyleDraft{Body: body, Generic: true})
		if _, err := ParseStyle(string(raw)); err != nil {
			t.Fatal("ordinary word blocked", err)
		}
	}
	if d, err := ParseStyle(`{"generic":false,"body":""}`); err != nil || d.Generic {
		t.Fatal(d, err)
	}
	d, err := ParseStyle(`{"generic":"true","body":"` + strings.Repeat("少说客套话", 30) + `"}`)
	if err != nil || !d.Generic || utf8.RuneCountInString(d.Body) != 120 {
		t.Fatal(d, err)
	}
	card, err := Parse(`{"naturalness":"3","social_timing":"4","grounding":"4","rhythm":"3","verdict":"NEEDS_IMPROVEMENT","scope":"GLOBAL_STYLE","lesson_key":"over_agreeable","lesson_body":"不要一味顺着对方夸"}`)
	if err != nil || card.Verdict != "needs_improvement" || card.Scope != "global_style" || card.Naturalness != 3 {
		t.Fatal(card, err)
	}
}
