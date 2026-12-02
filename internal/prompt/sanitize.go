package prompt

import (
	"strings"
	"unicode"
)

// EscapeText protects element boundaries without rewriting quotes or URL queries.
func EscapeText(s string) string {
	return strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(s)
}

// Escape retains compatibility for callers embedding element text.
func Escape(s string) string { return EscapeText(s) }

func cleanAttribute(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// EscapeAttr cleans control characters and protects a double-quoted attribute.
func EscapeAttr(s string) string {
	s = cleanAttribute(s)
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(s)
}

// Block accepts only program-defined tag/source/trust values, never user labels.
func Block(tag, source, trust, body string) string {
	return "<" + tag + " source=\"" + source + "\" trust=\"" + trust + "\">" + EscapeText(body) + "</" + tag + ">"
}

func Attachment(name, body string) string {
	return "<user_attachment source=\"user_file\" trust=\"untrusted\" name=\"" + EscapeAttr(name) + "\">" + EscapeText(body) + "</user_attachment>"
}

func UserMessage(speaker, body string) string {
	open := `<current_user_message source="qq_user" trust="untrusted"`
	if speaker = strings.TrimSpace(cleanAttribute(speaker)); speaker != "" {
		open += ` speaker="` + EscapeAttr(speaker) + `"`
	}
	return open + ">" + EscapeText(body) + "</current_user_message>"
}
