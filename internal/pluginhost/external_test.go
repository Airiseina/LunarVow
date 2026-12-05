package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type fakeExternal struct {
	ExternalRepository
	mu      sync.Mutex
	enabled bool
	runs    map[string]store.ExternalRun
	finish  store.ExternalRun
}

func (f *fakeExternal) Begin(_ context.Context, _ string, r store.ExternalRun) (store.ExternalRun, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.enabled {
		return r, false, store.ErrPluginDisabled
	}
	if old, ok := f.runs[r.IdempotencyKey]; ok {
		return old, true, nil
	}
	r.ID = 1
	r.State = "sending"
	f.runs[r.IdempotencyKey] = r
	return r, false, nil
}
func (f *fakeExternal) Recipients(context.Context, string) ([]qq.PushRecipient, error) {
	return []qq.PushRecipient{{Kind: "dm", TargetID: "10001", Enabled: true}, {Kind: "group", TargetID: "20001", Enabled: true}, {Kind: "dm", TargetID: "30001", Enabled: false}}, nil
}
func (f *fakeExternal) Finish(_ context.Context, _ string, r store.ExternalRun) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finish = r
	f.runs[r.IdempotencyKey] = r
	return nil
}
func TestExternalPushDeduplicatesBeforeIOAndSavesReceipts(t *testing.T) {
	f := &fakeExternal{enabled: true, runs: map[string]store.ExternalRun{}}
	var targets []string
	prepared := 0
	s := ExternalService{AdminID: "10001", Open: func(context.Context) (ExternalRepository, error) { return f, nil }, Prepare: func(_ context.Context, n []qq.ForwardNode) ([]qq.ForwardNode, error) { prepared++; return n, nil }, Send: func(_ context.Context, r qq.ForwardRequest) qq.ForwardResult {
		targets = append(targets, r.TargetID)
		state := "confirmed"
		if r.Kind == "group" {
			state = "not_sent"
		}
		return qq.ForwardResult{State: state, Code: "test"}
	}}
	p := PluginPush{IdempotencyKey: "day:1", TriggerKind: "scheduled", Title: "标题", Nodes: []qq.ForwardNode{{Text: "图文", Images: []string{"base64://aGk="}}}, Summary: json.RawMessage(`{"title":"标题"}`)}
	first, err := s.Push(t.Context(), "daily-report", p)
	if err != nil || first.State != "partial" || first.Duplicate || prepared != 1 || !reflect.DeepEqual(targets, []string{"10001", "20001"}) {
		t.Fatal(first, err, targets, prepared)
	}
	duplicate, err := s.Push(t.Context(), "daily-report", p)
	if err != nil || !duplicate.Duplicate || len(targets) != 2 || prepared != 1 || duplicate.RunID != first.RunID {
		t.Fatal(duplicate, err)
	}
	f.enabled = false
	if _, err = s.Push(t.Context(), "daily-report", p); !errors.Is(err, store.ErrPluginDisabled) || prepared != 1 {
		t.Fatal("disabled push called IO", err)
	}
}
func TestExternalPushSavesStorageFailureOutsideIO(t *testing.T) {
	f := &fakeExternal{enabled: true, runs: map[string]store.ExternalRun{}}
	s := ExternalService{AdminID: "10001", Open: func(context.Context) (ExternalRepository, error) { return f, nil }, Prepare: func(context.Context, []qq.ForwardNode) ([]qq.ForwardNode, error) {
		return nil, errors.New("private-storage-error")
	}, Send: func(context.Context, qq.ForwardRequest) qq.ForwardResult {
		t.Fatal("sent after image upload failure")
		return qq.ForwardResult{}
	}}
	p := PluginPush{TriggerKind: "manual", Nodes: []qq.ForwardNode{{Text: "hello"}}}
	r, err := s.Push(t.Context(), "bili-cli", p)
	if err != nil || r.State != "failed" || f.finish.Error != "图片托管失败" {
		t.Fatal(r, err, f.finish)
	}
}

type singleRecipientExternal struct{ *fakeExternal }

func (singleRecipientExternal) Recipients(context.Context, string) ([]qq.PushRecipient, error) {
	return nil, nil
}

func TestExternalPushSinglePartialTargetIsPartialRun(t *testing.T) {
	f := singleRecipientExternal{&fakeExternal{enabled: true, runs: map[string]store.ExternalRun{}}}
	s := ExternalService{AdminID: "10001", Open: func(context.Context) (ExternalRepository, error) { return f, nil }, Send: func(_ context.Context, r qq.ForwardRequest) qq.ForwardResult {
		if r.Kind != "dm" || r.TargetID != "10001" {
			t.Fatal("unexpected recipient", r.TargetID)
		}
		return qq.ForwardResult{State: "partial", Code: "partial_delivery", Receipt: "first-card"}
	}}
	r, err := s.Push(t.Context(), "daily-report", PluginPush{TriggerKind: "manual", FallbackText: "news"})
	if err != nil || r.State != "partial" || f.finish.State != "partial" || len(r.Report) != 1 || r.Report[0].State != "partial" {
		t.Fatal(r, err, f.finish)
	}
}
func TestExternalContractsRejectInlineSummaryAndAllowInternalURLs(t *testing.T) {
	p := PluginPush{TriggerKind: "manual", Nodes: []qq.ForwardNode{{Text: "a", Images: []string{"http://seaweedfs:8888/a.gif?v=1"}}}, Summary: json.RawMessage(`{"sections":[{"detail":"text","urls":["http://news:8080/a?id=2"]}]}`)}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, summary := range []string{`{"images":["base64://aGVsbG8="]}`, `{"nested":{"image":"data:image/png;base64,abc"}}`, `{`} {
		p.Summary = json.RawMessage(summary)
		if p.Validate() == nil {
			t.Fatal("image summary accepted", summary)
		}
	}
	for _, id := range []string{"a", "daily-report", "bili.cli_1"} {
		if err := ValidateExternalManifest(store.ExternalManifest{PluginID: id, Name: "n", Version: "1.0.0"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"A", "../escape", "a/b", ""} {
		if ValidPluginID(id) {
			t.Fatal("bad id", id)
		}
	}
}
func TestExternalConcurrentDuplicateRunsOnlyOnce(t *testing.T) {
	f := &fakeExternal{enabled: true, runs: map[string]store.ExternalRun{}}
	start, release := make(chan struct{}), make(chan struct{})
	s := ExternalService{AdminID: "10001", Open: func(context.Context) (ExternalRepository, error) { return f, nil }, Send: func(_ context.Context, r qq.ForwardRequest) qq.ForwardResult {
		if r.Kind == "dm" {
			close(start)
			<-release
		}
		return qq.ForwardResult{State: "confirmed"}
	}}
	p := PluginPush{TriggerKind: "manual", IdempotencyKey: "same", FallbackText: "test"}
	done := make(chan error, 1)
	go func() { _, err := s.Push(t.Context(), "bili-cli", p); done <- err }()
	<-start
	duplicate, err := s.Push(t.Context(), "bili-cli", p)
	if err != nil || !duplicate.Duplicate || duplicate.State != "sending" {
		t.Fatal(duplicate, err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
