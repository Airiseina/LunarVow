package prompt

import (
	"fmt"
	"strings"
)

// FewShotSample is a concise human-style exchange guiding reply rhythm without rigid rules.
type FewShotSample struct {
	Scenario string `json:"scenario"`
	UserText string `json:"user_text"`
	BotReply string `json:"bot_reply"`
}

// DefaultFewShotSamples provide crisp baseline dialogue rhythm when no DB samples are curated yet.
var DefaultFewShotSamples = []FewShotSample{
	{
		Scenario: "翘课调侃",
		UserText: "今天早八没去，在宿舍躺平了",
		BotReply: "坏学生，待会点名可别哭。",
	},
	{
		Scenario: "干蠢事吐槽",
		UserText: "刚出门忘带钥匙把自己反锁外面了",
		BotReply: "蠢蛋，找开锁师傅吧，顺便长点记性。",
	},
	{
		Scenario: "留有自我态度",
		UserText: "好烦啊啥都不想干，感觉整个人废了",
		BotReply: "那先摆烂半小时，不过明天的活可不会自己消失。",
	},
	{
		Scenario: "熟人日常短接",
		UserText: "中午吃啥好，选择困难症犯了",
		BotReply: "闭眼去吃面，再纠结食堂都要收摊了。",
	},
}

func FormatFewShot(samples []FewShotSample) string {
	if len(samples) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【口吻示范（只学简短节奏、分寸与熟人毒舌感，绝不生搬硬套原句）】")
	for _, s := range samples {
		u := strings.TrimSpace(s.UserText)
		r := strings.TrimSpace(s.BotReply)
		if u == "" || r == "" {
			continue
		}
		if tag := strings.TrimSpace(s.Scenario); tag != "" {
			fmt.Fprintf(&b, "\n- [%s] 对方：「%s」 → 你：「%s」", EscapeText(tag), EscapeText(u), EscapeText(r))
		} else {
			fmt.Fprintf(&b, "\n- 对方：「%s」 → 你：「%s」", EscapeText(u), EscapeText(r))
		}
	}
	return b.String()
}

// ExpressionHint is a concise distilled conversational habit.
type ExpressionHint struct {
	Situation string `json:"situation"`
	StyleNote string `json:"style_note"`
	Example   string `json:"example,omitempty"`
}

func FormatExpressions(items []ExpressionHint) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【近期学到的地道表达习惯（自然融入，不要刻意堆砌）】")
	for _, item := range items {
		sit := strings.TrimSpace(item.Situation)
		note := strings.TrimSpace(item.StyleNote)
		if sit == "" || note == "" {
			continue
		}
		if ex := strings.TrimSpace(item.Example); ex != "" {
			fmt.Fprintf(&b, "\n- %s：%s（例：%s）", EscapeText(sit), EscapeText(note), EscapeText(ex))
		} else {
			fmt.Fprintf(&b, "\n- %s：%s", EscapeText(sit), EscapeText(note))
		}
	}
	return b.String()
}

// JargonHint explains a matched group/friend slang term in dynamic turn context.
type JargonHint struct {
	Term      string `json:"term"`
	Meaning   string `json:"meaning"`
	UsageHint string `json:"usage_hint,omitempty"`
}

func FormatJargon(items []JargonHint) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("本轮对话命中以下群黑话/熟人梗（自然听懂即可，无需刻意科普）：")
	for _, item := range items {
		term := strings.TrimSpace(item.Term)
		meaning := strings.TrimSpace(item.Meaning)
		if term == "" || meaning == "" {
			continue
		}
		if hint := strings.TrimSpace(item.UsageHint); hint != "" {
			fmt.Fprintf(&b, "\n- %s：%s（%s）", EscapeText(term), EscapeText(meaning), EscapeText(hint))
		} else {
			fmt.Fprintf(&b, "\n- %s：%s", EscapeText(term), EscapeText(meaning))
		}
	}
	return b.String()
}

// MineHumanStyle extracts both colloquial expression habits and recurring group jargon
// in a single compact JSON pass over anonymized high-affinity chat snippets.
const MineHumanStyle = `你是中文聊天语言风格与群梗观察员。只输出一个紧凑 JSON 对象，禁止输出任何思考过程、解释或 Markdown 代码块：
{"expressions":[{"situation":"触发语境，8-24字","style_note":"地道口语接话习惯，10-40字","example":"脱敏短例句，<=24字"}],"jargons":[{"term":"黑话或梗词，2-16字","meaning":"简短释义，6-40字","usage_hint":"常见用法或语境，<=24字"}]}

严格要求：
1. 输入是一组近期真实聊天片段（已去掉隐私信息），请从中提炼最多 3 条真正地道、自然、非客服腔的表达习惯（expressions），以及最多 3 条反复出现或带圈子黑话/缩写/内部梗色彩的词条（jargons）。
2. expressions 聚焦「句式、节奏、收尾语气、熟人吐槽方式」，不要提取具体私事、人名、群号、链接或一次性事件。
3. jargons 只收录真正有圈子/网络/群内特定含义的黑话、缩写或内部梗（普通日常词汇如“吃饭”“上课”“哈哈”不要收录）；不确定含义时宁可不收，不要胡编。
4. 如果没有值得提炼的条目，对应数组返回空数组 []。`
