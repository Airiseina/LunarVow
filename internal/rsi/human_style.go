package rsi

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type ExpressionCandidate struct {
	Situation string `json:"situation"`
	StyleNote string `json:"style_note"`
	Example   string `json:"example,omitempty"`
}

type JargonCandidate struct {
	Term      string `json:"term"`
	Meaning   string `json:"meaning"`
	UsageHint string `json:"usage_hint,omitempty"`
}

type HumanStyleInput struct {
	Scope    string   `json:"scope"`
	Snippets []string `json:"snippets"`
}

type HumanStyleResult struct {
	Expressions []ExpressionCandidate `json:"expressions"`
	Jargons     []JargonCandidate     `json:"jargons"`
}

// ParseHumanStyle parses the compact JSON produced by prompt.MineHumanStyle,
// stripping reasoning tags/fences and discarding malformed or identifier-leaking entries.
func ParseHumanStyle(raw string) (HumanStyleResult, error) {
	var parsed struct {
		Expressions []ExpressionCandidate `json:"expressions"`
		Jargons     []JargonCandidate     `json:"jargons"`
	}
	if err := decode(raw, &parsed); err != nil {
		return HumanStyleResult{}, err
	}
	var out HumanStyleResult
	seenSit := map[string]bool{}
	for _, e := range parsed.Expressions {
		sit := clipRunes(clean(e.Situation), 40)
		note := clipRunes(clean(e.StyleNote), 80)
		ex := clipRunes(clean(e.Example), 48)
		if utf8.RuneCountInString(sit) < 3 || utf8.RuneCountInString(note) < 4 {
			continue
		}
		if identifier.MatchString(sit) || identifier.MatchString(note) || identifier.MatchString(ex) {
			continue
		}
		k := strings.ToLower(sit)
		if seenSit[k] {
			continue
		}
		seenSit[k] = true
		out.Expressions = append(out.Expressions, ExpressionCandidate{
			Situation: sit,
			StyleNote: note,
			Example:   ex,
		})
		if len(out.Expressions) >= 3 {
			break
		}
	}
	seenTerm := map[string]bool{}
	for _, j := range parsed.Jargons {
		term := clipRunes(clean(j.Term), 24)
		meaning := clipRunes(clean(j.Meaning), 80)
		hint := clipRunes(clean(j.UsageHint), 48)
		if utf8.RuneCountInString(term) < 2 || utf8.RuneCountInString(meaning) < 3 {
			continue
		}
		if identifier.MatchString(term) || identifier.MatchString(meaning) || identifier.MatchString(hint) {
			continue
		}
		k := strings.ToLower(term)
		if seenTerm[k] {
			continue
		}
		seenTerm[k] = true
		out.Jargons = append(out.Jargons, JargonCandidate{
			Term:      term,
			Meaning:   meaning,
			UsageHint: hint,
		})
		if len(out.Jargons) >= 3 {
			break
		}
	}
	return out, nil
}

// SanitizeFewShotPair normalizes a candidate few-shot Q&A pair and checks whether it is clean enough for staging.
func SanitizeFewShotPair(userText, botReply string) (string, string, error) {
	u := clipRunes(clean(userText), 80)
	r := clipRunes(clean(botReply), 80)
	if utf8.RuneCountInString(u) < 2 || utf8.RuneCountInString(r) < 2 {
		return "", "", errors.New("few-shot pair too short")
	}
	if identifier.MatchString(u) || identifier.MatchString(r) {
		return "", "", errors.New("few-shot pair contains identifier")
	}
	return u, r, nil
}
