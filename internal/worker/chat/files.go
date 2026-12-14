package chat

import (
	"context"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/telemetry"

	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type fileContent struct {
	Name, Body string
	Failed     bool
}
type turnFiles map[string][]fileContent

func (w Worker) readFiles(ctx context.Context, ledger turnLedger, t *store.Turn) turnFiles {
	result := turnFiles{}
	files, err := ledger.ChatFiles(ctx, t)
	if err != nil || len(files) == 0 {
		return result
	}
	ctx, span := telemetry.Start(ctx, "chat.read_files", attribute.Int("items", len(files)))
	defer span.End()
	budget := 1800
	for _, file := range files {
		if budget <= 0 || w.ReadFile == nil {
			break
		}
		call, cancel := context.WithTimeout(ctx, 8*time.Second)
		body, err := w.ReadFile(call, t.Message, file.Reference)
		cancel()
		if err != nil {
			telemetry.Fail(span, "file_read_failed", "")
			result[file.Event] = append(result[file.Event], fileContent{Name: file.Reference.Data["name"], Failed: true})
			continue
		}
		chunks := memory.ChunkArtifact(file.Reference.Data["name"], body)
		var facts []memory.Fact
		for i, c := range chunks {
			facts = append(facts, memory.Fact{ID: int64(i + 1), Body: c.SearchText()})
		}
		query := t.Message.Text
		if query == "" {
			query = "文件内容"
		}
		ids := retriever.Keywords(query, facts, 3)
		if len(ids) == 0 {
			for i := range min(3, len(chunks)) {
				ids = append(ids, int64(i+1))
			}
		}
		var content strings.Builder
		for _, id := range ids {
			text := chunks[id-1].SearchText()
			length := len([]rune(text))
			if length > budget {
				continue
			}
			budget -= length
			content.WriteString(text + "\n")
		}
		if content.Len() > 0 {
			result[file.Event] = append(result[file.Event], fileContent{Name: file.Reference.Data["name"], Body: content.String()})
		}
	}
	return result
}

func withFileContext(input []model.Message, files turnFiles) []model.Message {
	if len(files) == 0 {
		return input
	}
	out := append([]model.Message(nil), input...)
	// Map iteration must not randomize the prefix or the order of evidence.
	keys := make([]string, 0, len(files))
	for event := range files {
		keys = append(keys, event)
	}
	sort.Strings(keys)
	for _, event := range keys {
		for _, file := range files[event] {
			if file.Failed {
				out = append(out, model.RuntimeMessage("文件未能读取："+file.Name))
				continue
			}
			out = append(out, model.Message{Role: "user", Kind: "context", EventID: event, Text: prompt.Attachment(file.Name, file.Body)})
		}
	}

	return out
}

// Keep the callback limited to a received QQ file, never a user-selected host path.
type readFile func(context.Context, qq.Message, qq.Segment) (string, error)

func fileText(files []fileContent) string {
	var text strings.Builder
	for _, file := range files {
		if !file.Failed {
			text.WriteString("文件：" + file.Name + "\n" + file.Body + "\n")
		}
	}
	return text.String()
}
