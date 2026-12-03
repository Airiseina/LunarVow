package briefing

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// OneBot: malformed/missing/unsupported API and NapCat parameter errors.
// Permission, account risk-control and transport failures are not protocol errors.
func ProtocolRejected(code int) bool {
	return code == 100 || code == 200 || code == 1200 || code == 1400 || code == 1404 || code == 1405 || code == 10002 || code == 10003
}

func Forward(account string, target Recipient, edition Edition, now time.Time) (string, map[string]any, string) {
	topics := []string{}
	sources := map[string]bool{}
	seen := map[string]bool{}
	for _, v := range edition.Items {
		if !seen[v.Topic] {
			topics = append(topics, v.Topic)
			seen[v.Topic] = true
		}
		sources[v.Source] = true
	}
	bj := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	header := fmt.Sprintf("LunarVow 热点简报 · %s\n主题：%s\n精选 %d 条 · %d 个信息源", bj.Format("2006-01-02"), Clip(strings.Join(topics, "、"), 200), len(edition.Items), len(sources))
	if len(edition.Warnings) > 0 {
		header += "\n部分信源或总结不可用，已采用可用资料。"
	}
	nodes := []any{}
	add := func(text string) {
		nodes = append(nodes, map[string]any{"type": "node", "data": map[string]any{"uin": json.Number(account), "name": "LunarVow 热点简报", "content": []any{map[string]any{"type": "text", "data": map[string]string{"text": text}}}}})
	}
	add(header)
	var fallback strings.Builder
	fallback.WriteString(header)
	fallbackItems := 0
	for i, v := range edition.Items {
		text := fmt.Sprintf("[%s] %s\n%s\n来源：%s\n%s", v.Topic, v.Title, v.Summary, v.Source, v.URL)
		add(text)
		if i < 10 {
			block := fmt.Sprintf("\n\n%d. %s\n%s\n%s", i+1, Clip(v.Title, 80), Clip(v.Summary, 80), v.URL)
			if utf8.RuneCountInString(fallback.String())+utf8.RuneCountInString(block) <= 4900 {
				fallback.WriteString(block)
				fallbackItems++
			}
		}
	}
	if len(edition.Items) > fallbackItems {
		fmt.Fprintf(&fallback, "\n（文本兼容模式展示%d条，共%d条；完整内容见管理面板归档）", fallbackItems, len(edition.Items))
	}
	op := "send_private_forward_msg"
	params := map[string]any{"user_id": json.Number(target.TargetID), "messages": nodes}
	if target.Kind == "group" {
		op = "send_group_forward_msg"
		delete(params, "user_id")
		params["group_id"] = json.Number(target.TargetID)
	}
	return op, params, fallback.String()
}
func TextParams(target Recipient, text string) (string, map[string]any) {
	params := map[string]any{"message": []any{map[string]any{"type": "text", "data": map[string]string{"text": text}}}}
	if target.Kind == "group" {
		params["group_id"] = json.Number(target.TargetID)
		return "send_group_msg", params
	}
	params["user_id"] = json.Number(target.TargetID)
	return "send_private_msg", params
}
