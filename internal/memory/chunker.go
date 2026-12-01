package memory

import "strings"

const MaxArtifactBytes = 256 << 10

type ArtifactChunk struct {
	Index          int       `json:"chunk_index"`
	HeadingPath    string    `json:"heading_path"`
	ContextSummary string    `json:"context_summary"`
	Body           string    `json:"body"`
	Embedding      []float32 `json:"-"`
	VectorSpace    string    `json:"-"`
}

func (c ArtifactChunk) SearchText() string {
	text := "【来源：" + c.HeadingPath + "】\n"
	if c.ContextSummary != "" {
		text += "背景：" + c.ContextSummary + "\n"
	}
	return text + c.Body
}

// ChunkArtifact preserves headings and paragraph/code boundaries before splitting oversized units.
func ChunkArtifact(name, body string) []ArtifactChunk {
	var out []ArtifactChunk
	stack := [4]string{}
	path := func() string {
		parts := []string{name}
		for _, h := range stack {
			if h != "" {
				parts = append(parts, h)
			}
		}
		return strings.Join(parts, " > ")
	}
	currentPath, current, paragraph := "", "", ""
	flush := func() {
		if strings.TrimSpace(current) != "" {
			out = append(out, ArtifactChunk{Index: len(out), HeadingPath: currentPath, Body: strings.TrimSpace(current)})
		}
		current = ""
	}
	add := func(unit string) {
		unit = strings.TrimSpace(unit)
		if unit == "" {
			return
		}
		heading := path()
		for _, part := range splitLongArtifact(unit) {
			if current != "" && (currentPath != heading || len([]rune(current)) >= 450 || len([]rune(current))+len([]rune(part))+2 > 650) {
				flush()
			}
			currentPath = heading
			if current != "" {
				current += "\n\n"
			}
			current += part
		}
	}
	flushParagraph := func() { add(paragraph); paragraph = "" }
	fence := ""
	var code []string
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if fence != "" {
			code = append(code, line)
			if strings.HasPrefix(trim, fence) {
				add(strings.Join(code, "\n"))
				code = nil
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			flushParagraph()
			fence = trim[:3]
			code = []string{line}
			continue
		}
		level := 0
		for level < len(trim) && trim[level] == '#' {
			level++
		}
		if level >= 1 && level <= 4 && len(trim) > level && (trim[level] == ' ' || trim[level] == '\t') {
			flushParagraph()
			flush()
			stack[level-1] = strings.TrimSpace(strings.Trim(trim[level:], " #\t"))
			for i := level; i < 4; i++ {
				stack[i] = ""
			}
			continue
		}
		if trim == "" {
			flushParagraph()
			continue
		}
		if paragraph != "" {
			paragraph += "\n"
		}
		paragraph += line
	}
	if len(code) > 0 {
		add(strings.Join(code, "\n"))
	}
	flushParagraph()
	flush()
	return out
}

func splitLongArtifact(text string) []string {
	runes := []rune(text)
	if len(runes) <= 650 {
		return []string{text}
	}
	var out []string
	for start := 0; start < len(runes); {
		end := min(start+650, len(runes))
		if end < len(runes) {
			for i := min(start+450, len(runes)-1); i < end; i++ {
				if strings.ContainsRune("。！？!?\n", runes[i]) {
					end = i + 1
					break
				}
			}
		}
		out = append(out, string(runes[start:end]))
		if end == len(runes) {
			break
		}
		start = max(start+1, end-80)
	}
	return out
}
