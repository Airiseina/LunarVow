package memory

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// A structured card retains a readable projection for search and source attribution.
type Card struct {
	Value     string   `json:"value,omitempty"`
	Month     int      `json:"month,omitempty"`
	Day       int      `json:"day,omitempty"`
	Precision string   `json:"precision,omitempty"`
	Actor     string   `json:"actor,omitempty"`
	When      string   `json:"when,omitempty"`
	Place     string   `json:"place,omitempty"`
	People    []string `json:"people,omitempty"`
	Steps     []string `json:"steps,omitempty"`
	Event     string   `json:"event,omitempty"`
}
type Note struct {
	Key, Body, Format, Kind string
	Card                    Card
	Public                  bool
	FromTrajectory          bool
}

func Describe(key, body, event string) Note {
	n := Note{Key: key, Body: body, Format: "simple_note", Kind: "semantic"}
	switch key {
	case "生日", "作息", "称呼":
		n.Format, n.Card = "json_card", Card{Value: body}
		if key == "生日" {
			value := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(body, "我的生日是")), "。")
			for _, layout := range []string{"2006-01-02", "1月2日", "1月2号", "01-02", "1月"} {
				if d, err := time.Parse(layout, value); err == nil {
					n.Card.Month = int(d.Month())
					n.Card.Precision = "month"
					if layout != "1月" {
						n.Card.Day = d.Day()
						n.Card.Precision = "day"
					}
					break
				}
			}
		}
		if key == "作息" {
			n.Kind = "procedural"
		}
	case "交流习惯", "流程", "习惯":
		n.Format, n.Kind = "json_card", "procedural"
		n.Card = Card{Steps: strings.FieldsFunc(body, func(r rune) bool { return strings.ContainsRune("→、；", r) })}
	case "经历", "共同经历", "约定":
		n.Format, n.Kind = "enhanced_note", "episodic"
		// Explicit cards can preserve a participant list, time precision and place.
		var c Card
		if json.Unmarshal([]byte(body), &c) == nil && c.Value != "" && (c.When != "" || c.Place != "" || len(c.People) > 0) {
			c.Event = event
			n.Card, n.Format = c, "advanced_json_card"
		}
	default:
		if utf8.RuneCountInString(body) > 80 {
			n.Format = "enhanced_note"
		}
	}
	return n
}

// LocalNote is the bot's classifier when running without a remote model.
func LocalNote(text, event string) (Note, bool) {
	if !CanClassify(text) {
		return Note{}, false
	}
	i, command := Parse(text)
	if !command {
		return NaturalNote(text, event)
	}
	if i.Kind == "extract" {
		return NaturalNote(i.Value, event)
	}
	if (i.Kind != "put" && i.Kind != "correct") || i.Key == "" || utf8.RuneCountInString(i.Key) > 50 ||
		i.Value == "" || len(i.Value) > 1200 || LocalOnly(i.Value) {
		return Note{}, false
	}
	n := Describe(i.Key, i.Value, event)
	if i.Key == "偏好" || i.Key == "兴趣" || i.Key == "爱好" {
		n.Public = publicHobby(i.Value)
	}
	return n, true
}

// Recognize unambiguous first-person facts in ordinary conversation.
func NaturalNote(text, event string) (Note, bool) {
	key, value, ok := Extract(text)
	if !ok {
		line := strings.TrimSpace(text)
		if strings.ContainsAny(line, "?？\n") || utf8.RuneCountInString(line) > 200 {
			return Note{}, false
		}
		for _, p := range []struct{ prefix, key string }{{"我习惯", "习惯"}, {"我希望你以后", "交流习惯"}, {"我和你约好", "约定"}, {"我第一次", "经历"}, {"我的生日是", "生日"}} {
			if strings.HasPrefix(line, p.prefix) && len([]rune(strings.TrimPrefix(line, p.prefix))) >= 2 {
				n := Describe(p.key, strings.TrimSuffix(line, "。"), event)
				return n, true
			}
		}
		return Note{}, false
	}
	n := Describe(key, value, event)
	n.Public = publicHobby(value)
	return n, true
}

// Offline classification recognizes an explicitly named pastime. Unclear or mixed
// statements remain private.
func publicHobby(value string) bool {
	if strings.ContainsAny(value, "，,。；;、:：") {
		return false
	}
	if Sensitive(value) {
		return false
	}
	for _, p := range []string{"玩", "看动漫", "听音乐", "打篮球", "踢足球", "下棋"} {
		if strings.HasPrefix(value, p) {
			return true
		}
	}
	return false
}

// Classified accepts the model's decision for the original speaker's event.
func Classified(raw, source, event string) (Note, bool, error) {
	var decision struct {
		Keep       *bool  `json:"keep"`
		Key        string `json:"key"`
		Value      string `json:"value"`
		Visibility string `json:"visibility"`
	}
	if json.Unmarshal([]byte(raw), &decision) != nil || decision.Keep == nil {
		return Note{}, false, errors.New("missing memory classification decision")
	}
	if !*decision.Keep || !CanClassify(source) {
		return Note{}, false, nil
	}
	key, value := Normalize(decision.Key), strings.TrimSpace(decision.Value)
	if key == "" || utf8.RuneCountInString(key) > 50 || value == "" || len(value) > 1200 ||
		(decision.Visibility != "private_only" && decision.Visibility != "chat_shareable") {
		return Note{}, false, errors.New("invalid memory classification")
	}
	n := Describe(key, value, event)
	n.Public = decision.Visibility == "chat_shareable" && !Sensitive(source) && !Sensitive(value)
	return n, true, nil
}

func CanClassify(line string) bool {
	line = strings.TrimSpace(line)
	return utf8.RuneCountInString(line) >= 3 && len(line) <= 1800 && !strings.HasPrefix(line, "/") && !Greeting(line) && !LocalOnly(line)
}

func NightWindow(now time.Time) (time.Time, bool) {
	local := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	return time.Date(local.Year(), local.Month(), local.Day(), 5, 0, 0, 0, local.Location()), local.Hour() >= 3 && local.Hour() < 5
}
func LocalOnly(text string) bool {
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"仅本地记住：", "仅本地记住:", "仅本地更正：", "仅本地更正:"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

var privateIdentifier = regexp.MustCompile(`(^|[^0-9])([1-9][0-9]{5}(18|19|20)[0-9]{2}(0[1-9]|1[0-2])([0-2][0-9]|3[01])[0-9]{3}[0-9Xx]|1[3-9][0-9]{9})([^0-9]|$)`)
var secretValue = regexp.MustCompile(`(?i)(密码|口令|password|api[_ -]?key|token)\s*([:：=]|是|为)\s*[^\s，。]+`)
var phoneNumber = regexp.MustCompile(`(^|[^0-9])(\+?86[ -]?)?1[3-9][0-9][ -]?[0-9]{4}[ -]?[0-9]{4}([^0-9]|$)`)

// Only concrete identifiers, labeled credentials and direct privacy requests
// override the model's visibility decision.
func Sensitive(text string) bool {
	return HardSensitive(text) || PrivateRequest(text)
}
func HardSensitive(text string) bool {
	return privateIdentifier.MatchString(text) || phoneNumber.MatchString(text) || secretValue.MatchString(text)
}
