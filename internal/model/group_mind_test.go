package model

import "testing"

func TestGroupDecisionJSON(t *testing.T) {
	for _, raw := range []string{
		`{"action":"chime_in_group","target_msg_index":2,"willingness":87,"inner_thought":"接梗","scene_type":"闲聊","reply_angle":"吐槽","sticker_intent":"","next_watch_note":"等后续"}`,
		"<think>先看下上下文</think>\n```json\n{\"action\":\"chime_in_group\",\"target_msg_index\":2,\"willingness\":87,\"inner_thought\":\"接梗\",\"scene_type\":\"闲聊\",\"reply_angle\":\"吐槽\",\"sticker_intent\":\"\",\"next_watch_note\":\"等后续\"}\n```",
	} {
		d, err := parseGroupDecision(raw)
		if err != nil || d.Target != 2 || d.Willingness != 87 || d.Watch != "等后续" {
			t.Fatal(raw, d, err)
		}
	}
	if stale, err := parseGroupDraftStale("```json\n{\"stale\":true}\n```"); err != nil || !stale {
		t.Fatal(stale, err)
	}
	for _, raw := range []string{`{}`, `{"action":"stay_silent","willingness":101}`, `{"action":"reply_message","willingness":42}`, `{"action":"bad","willingness":0}`} {
		if _, err := parseGroupDecision(raw); err == nil {
			t.Fatal(raw)
		}
	}
}
