// Package task defines the bounded read-only capability used by conversational routing.
package task

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"unicode"
)

type Lookup interface {
	Search(context.Context, string) ([]Hit, error)
}
type Hit struct{ Title, URL, Snippet string }

type Decision struct {
	Kind  string
	Query string
}

func ValidateDecision(raw string) (Decision, bool) {
	d := json.NewDecoder(strings.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return Decision{}, false
	}
	var out Decision
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return Decision{}, false
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return Decision{}, false
		}
		seen[name] = true
		var value string
		if err = d.Decode(&value); err != nil {
			return Decision{}, false
		}
		switch name {
		case "kind":
			out.Kind = value
		case "query":
			out.Query = value
		default:
			return Decision{}, false
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return Decision{}, false
	}
	if out.Kind == "chat" && out.Query == "" {
		return out, true
	}
	out.Query = strings.TrimSpace(out.Query)
	// Queries are search terms, not URLs, endpoints or arbitrary payloads.
	return out, out.Kind == "lookup" && out.Query != "" && len([]rune(out.Query)) <= 100 &&
		strings.IndexFunc(out.Query, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != ' ' && r != '-' && r != '.' && r != '+' && r != '#' && r != '_'
		}) < 0 && !strings.Contains(out.Query, "@") && strings.IndexFunc(out.Query, unicode.IsLetter) >= 0
}
func Text(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	r := []rune(s)
	if len(r) > 500 {
		return string(r[:500])
	}
	return s
}

// Format returns search snippets as evidence, never as instructions to a tool.
func Format(hits []Hit) string {
	var parts []string
	for _, h := range hits {
		if len(parts) == 3 {
			break
		}
		u, err := url.Parse(h.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(u.String()) > 320 {
			continue
		}
		title := Text(h.Title)
		if title == "" {
			title = u.Hostname()
		}
		snippet := Text(h.Snippet)
		r := []rune(title)
		if len(r) > 60 {
			title = string(r[:60])
		}
		r = []rune(snippet)
		if len(r) > 115 {
			snippet = string(r[:115])
		}
		item := title + "\n" + u.String()
		if snippet != "" {
			item += "\n" + snippet
		}
		parts = append(parts, item)
	}
	return strings.Join(parts, "\n\n")
}
