package chat

import (
	"context"
	"strings"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/prompt"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/sticker"
)

type forwardStore interface {
	ChatForwards(context.Context, *store.Turn) ([]store.ChatImage, error)
}

// Expansion is ephemeral input to this reply, never extraction or persistence.
func (w Worker) withForwards(ctx context.Context, ledger chatImageStore, t *store.Turn, input []model.Message) ([]model.Message, []store.ChatImage) {
	f, ok := ledger.(forwardStore)
	if !ok {
		return input, nil
	}
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	refs, err := f.ChatForwards(call, t)
	if err != nil {
		return input, nil
	}
	return w.expandForwards(call, refs, input)
}

func (w Worker) expandForwards(ctx context.Context, refs []store.ChatImage, input []model.Message) ([]model.Message, []store.ChatImage) {
	visited, seen := map[string]bool{}, map[string]bool{}
	var images []store.ChatImage
	var body strings.Builder
	nodes, remaining, failed := 0, 2400, false
	var expand func(string, string, int)
	expand = func(id, event string, depth int) {
		if depth > 2 || visited[id] || nodes >= 20 || ctx.Err() != nil {
			return
		}
		visited[id] = true
		if w.ReadForward == nil {
			failed = true
			return
		}
		entries, err := w.ReadForward(ctx, id)
		if err != nil {
			failed = true
			return
		}
		for _, node := range entries {
			if nodes >= 20 || ctx.Err() != nil {
				break
			}
			nodes++
			name := node.SenderName
			if name == "" {
				name = "群友"
			}
			if remaining > 1 {
				entry := sticker.Bound("["+name+"]: "+napcat.SegmentSummary(node.Segments), remaining-1)
				if entry != "" {
					body.WriteString(entry + "\n")
					remaining -= len([]rune(entry)) + 1
				}
			}
			for _, seg := range node.Segments {
				if ref, ok := sticker.Preview(seg); ok && len(images) < 20 {
					key, _ := sticker.Reference(ref)
					if key == "" && (ref.Data["url"] != "" || ref.Data["file"] != "") {
						key = ref.Data["url"] + "|" + ref.Data["file"]
					}
					if key == "" || !seen[key] {
						if key != "" {
							seen[key] = true
						}
						images = append(images, store.ChatImage{Event: event, Reference: ref, Source: seg, Kind: sticker.ClassifySegment(seg), Summary: seg.Data["summary"], FromForward: true})
					}
				}
				if seg.Type == "forward" && seg.Data["id"] != "" {
					expand(seg.Data["id"], event, depth+1)
				}
			}
		}
	}
	for _, ref := range refs {
		expand(ref.Reference.Data["id"], ref.Event, 1)
	}
	if body.Len() > 0 {
		input = append(input, model.Message{Role: "user", Kind: "context", Text: prompt.Background("qq_forward", "qq_user", "untrusted", body.String())})
	}
	if failed {
		input = append(input, model.RuntimeMessage("合并转发消息暂时未能展开。"))
	}
	return input, images
}
