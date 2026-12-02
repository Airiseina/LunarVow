package prompt

import "strings"

// Escape preserves text while preventing data from closing its enclosing block.
func Escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(s)
}

// Block accepts only program-defined tag/source/trust values, never user labels.
func Block(tag, source, trust, body string) string {
	return "<" + tag + " source=\"" + source + "\" trust=\"" + trust + "\">" + Escape(body) + "</" + tag + ">"
}

func Attachment(name, body string) string {
	return "<user_attachment source=\"user_file\" trust=\"untrusted\" name=\"" + Escape(name) + "\">" + Escape(body) + "</user_attachment>"
}
