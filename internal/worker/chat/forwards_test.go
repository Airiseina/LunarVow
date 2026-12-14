package chat

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"strconv"
	"strings"
	"testing"

	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestForwardExpansionLimitsAndAllImages(t *testing.T) {
	imageSeg := func(i int) qq.Segment {
		return qq.Segment{Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/" + strconv.Itoa(i)}}
	}
	forward := func(id string) qq.Segment { return qq.Segment{Type: "forward", Data: map[string]string{"id": id}} }
	var calls []string
	w := Worker{ReadForward: func(_ context.Context, id string) ([]napcat.ForwardNode, error) {
		calls = append(calls, id)
		switch id {
		case "root":
			return []napcat.ForwardNode{{SenderName: "小白", Segments: []qq.Segment{{Type: "text", Data: map[string]string{"text": "吃瓜"}}, imageSeg(1), imageSeg(1), forward("nested")}}}, nil
		case "nested":
			var segs []qq.Segment
			for i := 2; i <= 7; i++ {
				segs = append(segs, imageSeg(i))
			}
			segs = append(segs, forward("root"), forward("too-deep"))
			return []napcat.ForwardNode{{SenderName: "小黑", Segments: segs}}, nil
		default:
			return nil, errors.New("unexpected ID")
		}
	}}
	input, images := w.expandForwards(t.Context(), []store.ChatImage{{Event: "event", Reference: forward("root")}, {Event: "event", Reference: forward("root")}}, nil)
	if strings.Join(calls, ",") != "root,nested" || len(images) != 7 || len(input) != 1 || !strings.Contains(input[0].Text, "[小白]: 吃瓜") || !strings.Contains(input[0].Text, "[小黑]:") || !strings.Contains(input[0].Text, "untrusted") {
		t.Fatal(calls, len(images), input)
	}
	if input[0].Role != "user" || input[0].Kind != "context" || !strings.HasPrefix(input[0].Text, `<qq_forward source="qq_user" trust="untrusted">`) || strings.Contains(input[0].Text, "&lt;qq_forward") || strings.Contains(input[0].Text, "<turn_state") {
		t.Fatal("forward context lost its original trust boundary", input[0])
	}
	if !strings.Contains(input[0].Text, "[合并转发消息]\n[小黑]:") || strings.Count(input[0].Text, "\n") != 2 {
		t.Fatal("forwarded speakers must remain on separate lines", input[0].Text)
	}
	for _, img := range images {
		if img.Event != "event" {
			t.Fatal(img)
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 100, 100))); err != nil {
		t.Fatal(err)
	}
	order := []string{}
	w.Download = func(context.Context, qq.Segment) ([]byte, error) {
		order = append(order, "download")
		return raw.Bytes(), nil
	}
	known := func(context.Context, string, qq.Segment, []byte) (bool, []string, error) {
		order = append(order, "classify")
		return false, nil, nil
	}
	input = append([]model.Message{{Role: "user", EventID: "event", Text: "[合并转发消息]"}}, input...)
	out := w.prepareImages(t.Context(), &store.Turn{}, input, func(context.Context) bool { return true }, images, known)
	if len(out[0].Images) != 6 || out[0].ImageData == "" || out[0].Text != "[合并转发消息]" {
		t.Fatal(out[0])
	}
	urls := append([]string{out[0].ImageData}, out[0].Images...)
	total := 0
	for _, data := range urls {
		raw, err := base64.StdEncoding.DecodeString(strings.SplitN(data, ",", 2)[1])
		if err != nil {
			t.Fatal(err)
		}
		total += len(raw)
	}
	if total > store.MaxChatVisionTurnBytes || strings.Join(order, ",") != strings.TrimSuffix(strings.Repeat("download,classify,", 7), ",") {
		t.Fatal(total, order)
	}
	if !strings.Contains(out[len(out)-1].Text, "严禁描述") {
		t.Fatal(out)
	}
}

func TestForwardNodeTextAndImageGuardsAndFailure(t *testing.T) {
	refs := []store.ChatImage{{Event: "e", Reference: qq.Segment{Data: map[string]string{"id": "root"}}}}
	w := Worker{ReadForward: func(context.Context, string) ([]napcat.ForwardNode, error) {
		var nodes []napcat.ForwardNode
		for i := 0; i < 30; i++ {
			nodes = append(nodes, napcat.ForwardNode{SenderName: "用户" + strconv.Itoa(i), Segments: []qq.Segment{{Type: "text", Data: map[string]string{"text": strings.Repeat("字", 300)}}, {Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/" + strconv.Itoa(i)}}}})
		}
		return nodes, nil
	}}
	input, images := w.expandForwards(t.Context(), refs, nil)
	if len(images) != 20 || len(input) != 1 || strings.Contains(input[0].Text, "用户20") {
		t.Fatal(len(images), input)
	}
	// Text budget does not stop later nodes' pictures from reaching vision.
	if !strings.Contains(images[19].Reference.Data["url"], "/19") || len([]rune(input[0].Text)) > 2700 {
		t.Fatal(images[19], len([]rune(input[0].Text)))
	}
	body := strings.TrimSuffix(strings.SplitN(input[0].Text, ">", 2)[1], "</qq_forward>")
	if len([]rune(body)) > 2400 || !strings.HasSuffix(body, "\n") || !strings.Contains(body, "\n[用户1]:") {
		t.Fatal("forward text budget must include line separators", body)
	}
	w.ReadForward = func(context.Context, string) ([]napcat.ForwardNode, error) { return nil, errors.New("offline") }
	input, images = w.expandForwards(t.Context(), refs, nil)
	if len(images) != 0 || len(input) != 1 || !strings.Contains(input[0].Text, "暂时未能展开") {
		t.Fatal(input)
	}
}

func TestTwentyImagesGetFairBudget(t *testing.T) {
	var raw bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 31)
	}
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{6, 12, 20} {
		images := make([]store.ChatImage, n)
		for i := range images {
			images[i].Event = "e"
		}
		w := Worker{Download: func(context.Context, qq.Segment) ([]byte, error) { return raw.Bytes(), nil }}
		out := w.prepareImages(t.Context(), &store.Turn{}, []model.Message{{Role: "user", EventID: "e", Text: "图"}}, func(context.Context) bool { return true }, images, func(context.Context, string, qq.Segment, []byte) (bool, []string, error) { return false, nil, nil })
		if len(out[0].Images) != n-1 {
			t.Fatal(n, len(out[0].Images))
		}
		total := 0
		for _, data := range append([]string{out[0].ImageData}, out[0].Images...) {
			b, e := base64.StdEncoding.DecodeString(strings.SplitN(data, ",", 2)[1])
			if e != nil {
				t.Fatal(e)
			}
			total += len(b)
		}
		if total > 8<<20 {
			t.Fatal(n, total)
		}
	}
}
