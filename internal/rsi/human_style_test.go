package rsi

import (
	"testing"
)

func TestParseHumanStyleExtractsCleanExpressionsAndJargon(t *testing.T) {
	raw := `<think>分析一下群聊内容</think>
` + "```json\n" + `{
  "expressions": [
    {"situation": "对方干蠢事翻车时", "style_note": "先顺口吐槽一句再给短建议", "example": "蠢蛋，下次长点心。"},
    {"situation": "带网址泄露", "style_note": "访问 https://example.com 看看", "example": ""}
  ],
  "jargons": [
    {"term": "早八人", "meaning": "要上早上八点早课的大学生", "usage_hint": "抱怨起不来时用"},
    {"term": "x", "meaning": "太短应忽略", "usage_hint": ""},
    {"term": "QQ12345678", "meaning": "含账号应过滤", "usage_hint": ""}
  ]
}` + "\n```"

	got, err := ParseHumanStyle(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Expressions) != 1 || got.Expressions[0].Situation != "对方干蠢事翻车时" {
		t.Fatalf("unexpected expressions: %+v", got.Expressions)
	}
	if len(got.Jargons) != 1 || got.Jargons[0].Term != "早八人" {
		t.Fatalf("unexpected jargons: %+v", got.Jargons)
	}
}

func TestSanitizeFewShotPairRejectsIdentifiers(t *testing.T) {
	u, r, err := SanitizeFewShotPair("今天早八没去\n躺平了", "坏学生，待会点名可别哭。")
	if err != nil || u != "今天早八没去躺平了" || r != "坏学生，待会点名可别哭。" {
		t.Fatalf("unexpected sanitized pair: %q %q %v", u, r, err)
	}
	if _, _, err := SanitizeFewShotPair("加我123456789", "好呀"); err == nil {
		t.Fatal("expected identifier rejection")
	}
}
