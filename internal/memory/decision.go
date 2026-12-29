package memory

import (
	"encoding/json"
	"regexp"
	"strings"

	"lunarvow/internal/jsonobject"
)

type Statement struct {
	Role  string `json:"role"`
	Text  string `json:"text"`
	Event string `json:"event"`
}
type KnownFact struct {
	ID       int64  `json:"id"`
	Revision int64  `json:"revision"`
	Key      string `json:"key"`
	Body     string `json:"body"`
}
type Followup struct {
	Topic          string  `json:"topic"`
	Summary        string  `json:"summary"`
	DelayHours     float64 `json:"delay_hours"`
	GroupSpillover bool    `json:"group_spillover,omitempty"`
}
type Input struct {
	PendingSchedules []PendingSchedule `json:"pending_schedules,omitempty"`
	Attachments      []string          `json:"current_attachments,omitempty"`
	Kind             string            `json:"conversation_kind,omitempty"`
	Now              string            `json:"current_time,omitempty"`
	GroupActivity    []Statement       `json:"group_activity,omitempty"`
	Text             string            `json:"message"`
	MessageContext   string            `json:"message_context,omitempty"`
	History          []Statement       `json:"recent_messages,omitempty"`
	Facts            []KnownFact       `json:"memories,omitempty"`
}
type Decision struct {
	ParseWarning      string        `json:"-"`
	Schedules         []Schedule    `json:"schedules,omitempty"`
	Anniversaries     []Anniversary `json:"anniversaries,omitempty"`
	CancelScheduleIDs []int64       `json:"cancel_schedule_ids,omitempty"`
	Followup          *Followup     `json:"followup,omitempty"`
	Action            string        `json:"action"`
	MemoryID          int64         `json:"memory_id,omitempty"`
	Key               string        `json:"key,omitempty"`
	Value             string        `json:"value,omitempty"`
	Visibility        string        `json:"visibility,omitempty"`
	Private           bool          `json:"private_request,omitempty"`
}

func ParseDecision(raw string, in Input) (Decision, error) {
	var d Decision
	object, err := jsonobject.Extract(raw)
	if err != nil {
		return d, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(object), &fields) != nil {
		return d, jsonobject.ParseError("invalid_json")
	}
	d.Action = decisionString(fields, "action")
	d.Key = decisionString(fields, "key")
	d.Value = decisionString(fields, "value")
	d.Visibility = decisionString(fields, "visibility")
	if len(fields["memory_id"]) > 0 && string(fields["memory_id"]) != "null" {
		d.MemoryID, err = jsonobject.Integer(fields["memory_id"])
		if err != nil {
			d.ParseWarning = "invalid_memory_id"
		}
	}
	d.Private, _ = jsonobject.Boolean(fields["private_request"])
	parseDecisionExtras(fields, in, &d)
	hasExtras := len(d.Schedules) > 0 || len(d.Anniversaries) > 0 || len(d.CancelScheduleIDs) > 0 || d.Followup != nil
	// Accept the former extraction schema while operators change model presets.
	if d.Action == "" && hasExtras {
		d.Action = "none"
	}
	if d.Action == "" {
		n, keep, err := Classified(object, in.Text, "")
		if err != nil {
			return d, err
		}
		followup := d.Followup
		d.Action = "none"
		if keep {
			d = Decision{Action: "upsert", Key: n.Key, Value: n.Body, Visibility: "private_only"}
			if n.Public {
				d.Visibility = "chat_shareable"
			}
		}
		d.Followup = followup
	}
	invalid := func(reason string) (Decision, error) {
		if hasExtras {
			d.Action = "none"
			d.MemoryID = 0
			d.Key = ""
			d.Value = ""
			d.Visibility = ""
			d.ParseWarning = reason
			return d, nil
		}
		return d, jsonobject.ParseError(reason)
	}
	d.Key = Normalize(d.Key)
	d.Value = strings.TrimSpace(d.Value)
	switch d.Action {
	case "none":
		return d, nil
	case "upsert":
		if d.Key == "" || len([]rune(d.Key)) > 50 || d.Value == "" || len(d.Value) > 1200 {
			return invalid("invalid_memory_value")
		}
	case "set_visibility", "forget":
		if d.MemoryID == 0 && d.Key == "" {
			return invalid("missing_memory_target")
		}
	default:
		return invalid("invalid_memory_action")
	}
	if d.Action != "forget" && d.Visibility == "" {
		d.Visibility = "private_only"
	}
	if d.Action != "forget" && d.Visibility != "private_only" && d.Visibility != "chat_shareable" {
		return invalid("invalid_memory_visibility")
	}
	if d.Private || PrivateRequest(in.Text) {
		d.Visibility = "private_only"
		d.Private = true
	} else if d.Visibility == "chat_shareable" && ambiguousShare(in.Text) {
		if d.Action == "set_visibility" {
			d.Action, d.MemoryID, d.Key, d.Visibility = "none", 0, "", ""
		} else {
			d.Visibility = "private_only"
		}
	}
	if HardSensitive(d.Key + "=" + d.Value) {
		d.Visibility = "private_only"
	}
	return d, nil
}

// Keep negation attached to the disclosure verb. A negative preference such
// as “我不喜欢辣” says nothing about permission to discuss it.
const disclosure = `(?:(?:在|往|到)?群里[说提讲聊]|告诉别人|[跟和对向]别人[说提讲聊])`

var (
	refusal    = regexp.MustCompile(`[不别莫休没勿](?:要|能|可|准|许|想|希望|允许|让|有)?(?:让)?你?(?:可以)?再?` + disclosure)
	permission = regexp.MustCompile(`可以` + disclosure + `|` + disclosure + `(?:这个|了)?也(?:可以|没事|没关系|没有关系)`)
)

func PrivateRequest(text string) bool {
	text = strings.Join(strings.Fields(text), "")
	return hasAny(text, "替我保密", "帮我保密", "这事保密", "只在私聊提") || refusal.MatchString(text)
}

// Only veto ambiguous uses of the local permission phrases. Other wording
// remains available to the semantic extractor with the conversation context.
func ambiguousShare(text string) bool {
	text = strings.Join(strings.Fields(text), "")
	at := permission.FindStringIndex(text)
	if at == nil {
		return false
	}
	before, after := text[:at[0]], text[at[1]:]
	return strings.ContainsAny(text, "？?") ||
		strings.ContainsAny(after, "”’」』\"'") ||
		hasAny(before, "他说", "她说", "别人说", "有人说", "你说", "听说", "没说", "没说过", "不是说", "如果", "假如", "要是", "是否", "能否") ||
		hasAny(after, "吗", "么", "但我不", "我不想", "我没同意", "还是算了")
}

func ShareRequest(text string) bool {
	return !PrivateRequest(text) && permission.MatchString(strings.Join(strings.Fields(text), "")) && !ambiguousShare(text)
}
func hasAny(text string, phrases ...string) bool {
	for _, phrase := range phrases {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// LocalDecision handles common conversational requests when no remote analyzer
// is available. The remote analyzer receives the same bounded context.
func LocalDecision(in Input) Decision {
	if intent, ok := Parse(in.Text); ok && intent.Kind == "forget" {
		for _, fact := range in.Facts {
			if fact.Key == intent.Key {
				return Decision{Action: "forget", MemoryID: fact.ID, Key: fact.Key}
			}
		}
		if intent.Key != "" {
			return Decision{Action: "forget", Key: intent.Key}
		}
		return Decision{Action: "none"}
	}
	private := PrivateRequest(in.Text)
	forget := hasAny(in.Text, "忘掉", "忘了这", "别再记着", "不要再记")
	if !private && !forget && ShareRequest(in.Text) {
		return localShareDecision(in)
	}
	if !private && !forget && ambiguousShare(in.Text) {
		return Decision{Action: "none"}
	}
	n, keep := LocalNote(in.Text, "")
	if !keep {
		fact := strings.TrimSpace(in.Text)
		if comma := strings.IndexAny(fact, "，,"); comma >= 0 {
			fact = fact[:comma]
		}
		if !strings.ContainsAny(fact, "?？") && hasAny(fact, "我", "领养") && hasAny(fact, "出差", "准备", "领养", "养猫", "养了", "收养", "有一只", "搬家", "在学", "开始学") {
			key := "近况"
			if hasAny(fact, "猫", "宠物") {
				key = "宠物"
			}
			if hasAny(fact, "考", "雅思") {
				key = "考试计划"
			}
			n, keep = Describe(key, fact, ""), true
		}
	}
	if keep && !forget {
		if private {
			for _, fact := range in.Facts {
				if fact.Key == n.Key && fact.Body != "" && strings.Contains(n.Body, fact.Body) {
					return Decision{Action: "set_visibility", MemoryID: fact.ID, Key: fact.Key, Visibility: "private_only", Private: true}
				}
			}
		}
		visibility := "private_only"
		if n.Public && !private {
			visibility = "chat_shareable"
		}
		return Decision{Action: "upsert", Key: n.Key, Value: n.Body, Visibility: visibility, Private: private}
	}
	action, level := "set_visibility", "private_only"
	if forget {
		action = "forget"
		level = ""
	} else if !private {
		return Decision{Action: "none"}
	}
	var candidates []Fact
	for _, fact := range in.Facts {
		candidates = append(candidates, Fact{ID: fact.ID, Key: fact.Key, Body: fact.Body})
	}
	ranked := Rank(in.Text, candidates, 1)
	if len(ranked) == 0 && len(in.Facts) > 0 && hasAny(in.Text, "这件事", "那件事", "刚才", "刚刚", "这事", "这个", "我的", "记住不要告诉", "替我保密", "别往群里说") {
		ranked = []Fact{{ID: in.Facts[0].ID, Key: in.Facts[0].Key}}
	}
	if len(ranked) > 0 {
		return Decision{Action: action, MemoryID: ranked[0].ID, Key: ranked[0].Key, Visibility: level, Private: level == "private_only"}
	}
	if action == "set_visibility" {
		for i := len(in.History) - 1; i >= 0; i-- {
			if in.History[i].Role == "assistant" {
				continue
			}
			prior := LocalDecision(Input{Text: in.History[i].Text})
			if prior.Action == "upsert" {
				prior.Visibility = level
				prior.Private = level == "private_only"
				return prior
			}
		}
	}
	return Decision{Action: "none"}
}

// Only a named fact or a concrete new statement can be shared offline. Bare
// references (“这个”) and ties need the semantic extractor to resolve them.
func localShareDecision(in Input) Decision {
	target := permission.ReplaceAllString(strings.Join(strings.Fields(in.Text), ""), "")
	target = strings.Trim(target, "，,。！! ")
	target = strings.TrimSuffix(target, "这个")
	target = strings.Trim(target, "，,。！! ")
	n, stated := LocalNote(target, "")
	query := strings.NewReplacer("我的", "", "这个", "", "那件事", "", "这件事", "", "刚刚", "", "刚才", "", "聊的", "").Replace(target)
	if stated {
		query = n.Body
	}
	var candidates []Fact
	for _, f := range in.Facts {
		// “领养了一只猫” and “养猫” refer to the same topic.
		body := strings.ReplaceAll(f.Body, "养了一只", "养")
		candidates = append(candidates, Fact{ID: f.ID, Key: f.Key, Body: body})
	}
	ranked := Rank(query, candidates, 2)
	if len(ranked) == 1 {
		f := ranked[0]
		if f.ID > 0 && !HardSensitive(f.Key+"="+f.Body) {
			return Decision{Action: "set_visibility", MemoryID: f.ID, Key: f.Key, Visibility: "chat_shareable"}
		}
	}
	if len(ranked) == 0 && stated && !HardSensitive(n.Key+"="+n.Body) {
		return Decision{Action: "upsert", Key: n.Key, Value: n.Body, Visibility: "chat_shareable"}
	}
	return Decision{Action: "none"}
}
