package briefing

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"time"
	"unicode"

	"lunarvow/internal/qq"
)

type LocalEdition struct {
	IdempotencyKey string         `json:"idempotency_key"`
	Title          string         `json:"title"`
	TriggerKind    string         `json:"trigger_kind"`
	Sections       []LocalSection `json:"sections"`
}
type LocalSection struct {
	Name  string      `json:"name"`
	Items []LocalItem `json:"items"`
}
type LocalItem struct {
	Title  string   `json:"title"`
	Lead   string   `json:"lead"`
	Detail string   `json:"detail"`
	URLs   []string `json:"urls"`
	Source string   `json:"source"`
	Images []string `json:"images,omitempty"`
}
type IngestResult struct {
	RunID     int64  `json:"run_id"`
	State     string `json:"state"`
	Duplicate bool   `json:"duplicate"`
}

func (e LocalEdition) Count() int {
	count := 0
	for _, section := range e.Sections {
		count += len(section.Items)
	}
	return count
}
func (e LocalEdition) Validate() error {
	if strings.TrimSpace(e.IdempotencyKey) == "" || len(e.IdempotencyKey) > 128 || strings.ContainsFunc(e.IdempotencyKey, unicode.IsControl) {
		return errors.New("请提供最多128字节且无控制字符的幂等键")
	}
	if strings.TrimSpace(e.Title) == "" || (e.TriggerKind != "scheduled" && e.TriggerKind != "manual") || e.Count() == 0 {
		return errors.New("请提供标题、scheduled/manual 类型与新闻条目")
	}
	for _, section := range e.Sections {
		if strings.TrimSpace(section.Name) == "" {
			return errors.New("板块名称不能为空")
		}
		for _, item := range section.Items {
			if strings.TrimSpace(item.Title) == "" {
				return errors.New("新闻标题不能为空")
			}
			for _, link := range item.URLs {
				if err := ValidateURL(link); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// The archive has a distinct shape with no images field, making it impossible
// to accidentally persist the transient base64 bodies with a later edit.
type LocalSummary struct {
	Title    string           `json:"title"`
	Sections []SummarySection `json:"sections"`
}
type SummarySection struct {
	Name  string        `json:"name"`
	Items []SummaryItem `json:"items"`
}
type SummaryItem struct {
	Title  string   `json:"title"`
	Lead   string   `json:"lead"`
	Detail string   `json:"detail"`
	URLs   []string `json:"urls"`
	Source string   `json:"source"`
}

func (e LocalEdition) Summary() LocalSummary {
	summary := LocalSummary{Title: e.Title, Sections: []SummarySection{}}
	for _, section := range e.Sections {
		s := SummarySection{Name: section.Name, Items: []SummaryItem{}}
		for _, item := range section.Items {
			s.Items = append(s.Items, SummaryItem{item.Title, item.Lead, item.Detail, item.URLs, item.Source})
		}
		summary.Sections = append(summary.Sections, s)
	}
	return summary
}

// Process images outside SQL transactions. Invalid/excess images never discard text.
func (e LocalEdition) Prepare(ctx context.Context, save func(context.Context, []byte, string) (string, error)) (LocalEdition, error) {
	prepared := e
	prepared.Sections = make([]LocalSection, len(e.Sections))
	count := 0
	for si, section := range e.Sections {
		prepared.Sections[si] = LocalSection{Name: section.Name, Items: make([]LocalItem, len(section.Items))}
		for ii, item := range section.Items {
			out := item
			out.Images = nil
			for _, encoded := range item.Images {
				if count >= 15 {
					break
				}
				if !strings.HasPrefix(encoded, "base64://") || len(encoded) > base64.StdEncoding.EncodedLen(2<<20)+len("base64://") {
					continue
				}
				raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, "base64://"))
				if err != nil || len(raw) == 0 || len(raw) > 2<<20 {
					continue
				}
				cfg, ext, err := image.DecodeConfig(bytes.NewReader(raw))
				if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
					continue
				}
				if ext == "jpeg" {
					ext = "jpg"
				}
				url := encoded
				if save != nil {
					url, err = save(ctx, raw, ext)
					if err != nil {
						return LocalEdition{}, err
					}
				}
				out.Images = append(out.Images, url)
				count++
			}
			prepared.Sections[si].Items[ii] = out
		}
	}
	return prepared, nil
}

func (e LocalEdition) Forward(account string, target Recipient, now time.Time) (string, map[string]any, string, error) {
	nodes := []qq.ForwardNode{{Name: "📋 概览", Text: fmt.Sprintf("📋 概览\n%s\n%s · 共 %d 条", e.Title, now.In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("2006-01-02"), e.Count())}}
	index := 0
	for _, section := range e.Sections {
		var directory strings.Builder
		fmt.Fprintf(&directory, "【%s】", section.Name)
		for _, item := range section.Items {
			index++
			fmt.Fprintf(&directory, "\n#%d %s", index, item.Title)
		}
		nodes = append(nodes, qq.ForwardNode{Name: section.Name, Text: directory.String()})
	}
	index = 0
	var fallback strings.Builder
	fallback.WriteString(e.Title)
	for _, section := range e.Sections {
		for _, item := range section.Items {
			index++
			text := fmt.Sprintf("#%d 【%s】%s\n%s\n%s", index, section.Name, item.Title, item.Lead, item.Detail)
			if item.Source != "" {
				text += "\n来源：" + item.Source
			}
			for _, link := range item.URLs {
				text += "\n" + link
			}
			nodes = append(nodes, qq.ForwardNode{Name: section.Name, Text: text, Images: item.Images})
			block := fmt.Sprintf("\n#%d 【%s】%s\n%s", index, section.Name, item.Title, Clip(item.Lead, 80))
			if len(item.URLs) > 0 {
				block += "\n" + item.URLs[0]
			}
			if len([]rune(fallback.String()+block)) <= 4900 {
				fallback.WriteString(block)
			}
		}
	}
	op, params, err := qq.ForwardParams(account, qq.ForwardRequest{Kind: target.Kind, TargetID: target.TargetID, Nodes: nodes})
	return op, params, fallback.String(), err
}
