package qq

import (
	"strings"
	"unicode/utf8"
)

// SplitBubbles keeps code intact and bounds a conversational burst to three sends.
func SplitBubbles(text string) []string {
	text = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if text == "" {
		return nil
	}
	if strings.Contains(text, "```") {
		return []string{text}
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > 3 {
		lines = append(lines[:2], strings.Join(lines[2:], "\n"))
	}
	for i, line := range lines {
		if utf8.RuneCountInString(line) <= 25 && strings.HasSuffix(line, "。") && !strings.HasSuffix(line, "。。") {
			body := strings.TrimSuffix(line, "。")
			if body != "" && !strings.HasSuffix(body, "……") && !strings.HasSuffix(body, "...") {
				lines[i] = body
			}
		}
	}
	return lines
}
