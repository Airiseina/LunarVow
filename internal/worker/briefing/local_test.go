package briefing

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

func localFixture() LocalEdition {
	return LocalEdition{IdempotencyKey: "briefing:2026-12-03", Title: "今日热点", TriggerKind: "scheduled", Sections: []LocalSection{{Name: "要闻", Items: []LocalItem{{Title: "第一条", Lead: "导语", Detail: "详细要点", URLs: []string{"https://example.org/1", "http://news:8080/2?q=1"}, Source: "来源"}}}, {Name: "科技", Items: []LocalItem{{Title: "第二条", Lead: "另一导语"}}}}}
}
func localImage(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return "base64://" + base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestLocalTwoPartForwardAndTextArchive(t *testing.T) {
	e := localFixture()
	encoded := localImage(t)
	e.Sections[0].Items[0].Images = []string{encoded}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	prepared, err := e.Prepare(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	op, p, fallback, err := prepared.Forward("10001", Recipient{Kind: "group", TargetID: "30001"}, time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	var payload struct {
		Messages []struct {
			Data struct {
				Name    string
				Content []struct {
					Type string
					Data map[string]string
				}
			}
		}
	}
	if json.Unmarshal(raw, &payload) != nil {
		t.Fatal(string(raw))
	}
	n := payload.Messages
	if op != "send_group_forward_msg" || len(n) != 5 || n[0].Data.Name != "📋 概览" || !strings.Contains(n[1].Data.Content[0].Data["text"], "#1 第一条") || !strings.Contains(n[2].Data.Content[0].Data["text"], "#2 第二条") {
		t.Fatal(string(raw))
	}
	if len(n[3].Data.Content) != 2 || n[3].Data.Content[1].Type != "image" || n[3].Data.Content[1].Data["file"] != encoded || !strings.Contains(n[3].Data.Content[0].Data["text"], e.Sections[0].Items[0].URLs[1]) || !strings.Contains(fallback, "第一条") {
		t.Fatal(string(raw), fallback)
	}
	summary, _ := json.Marshal(e.Summary())
	if bytes.Contains(summary, []byte("base64")) || bytes.Contains(summary, []byte("images")) || !bytes.Contains(summary, []byte("详细要点")) {
		t.Fatal(string(summary))
	}
}

func TestLocalImagesHaveEditionWideBudget(t *testing.T) {
	e := localFixture()
	valid := localImage(t)
	e.Sections[0].Items[0].Images = []string{"base64://broken", "base64://" + strings.Repeat("A", base64.StdEncoding.EncodedLen(2<<20)+4)}
	for range 10 {
		e.Sections[0].Items[0].Images = append(e.Sections[0].Items[0].Images, valid)
	}
	for range 10 {
		e.Sections[1].Items[0].Images = append(e.Sections[1].Items[0].Images, valid)
	}
	saved := 0
	prepared, err := e.Prepare(t.Context(), func(_ context.Context, raw []byte, ext string) (string, error) {
		saved++
		if ext != "png" || len(raw) == 0 {
			t.Error("invalid picture")
		}
		return "http://filer:8888/buckets/lunarvow/briefing/image.png", nil
	})
	if err != nil || saved != 15 || len(prepared.Sections[0].Items[0].Images) != 10 || len(prepared.Sections[1].Items[0].Images) != 5 || prepared.Count() != 2 {
		t.Fatal(err, saved, prepared)
	}
	if e.Sections[0].Items[0].Images[0] != "base64://broken" {
		t.Fatal("input mutated")
	}
}

func TestCloudFallbackDue(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		mode, day, clock string
		want             bool
	}{{"off", "", "21:30", false}, {"cloud_only", "", "21:30", true}, {"cloud_fallback", "", "21:30", true}, {"cloud_fallback", "2026-12-03", "21:30", false}, {"cloud_fallback", "", "23:00", false}} {
		c := Config{Mode: tc.mode, PushTimeBJ: tc.clock, LastScheduledDay: tc.day}
		if c.CloudDue(now) != tc.want {
			t.Fatal(tc)
		}
	}
	if (Config{Enabled: true}).EffectiveMode() != "cloud_fallback" || (Config{}).EffectiveMode() != "off" {
		t.Fatal("legacy enabled compatibility")
	}
}
