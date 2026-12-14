package pluginhost

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type ExternalRepository interface {
	Register(context.Context, store.ExternalManifest) (bool, error)
	List(context.Context) ([]store.ExternalPlugin, error)
	Operate(context.Context, string, string, string) error
	Recipients(context.Context, string) ([]qq.PushRecipient, error)
	SaveRecipient(context.Context, string, qq.PushRecipient) error
	DeleteRecipient(context.Context, string, int64) error
	Runs(context.Context, string) ([]store.ExternalRun, error)
	Begin(context.Context, string, store.ExternalRun) (store.ExternalRun, bool, error)
	Finish(context.Context, string, store.ExternalRun) error
}
type ExternalService struct {
	HTTPClient        *http.Client
	Open              func(context.Context) (ExternalRepository, error)
	AdminID           string
	Send              func(context.Context, qq.ForwardRequest) qq.ForwardResult
	Prepare           func(context.Context, []qq.ForwardNode) ([]qq.ForwardNode, error)
	SummarizeBriefing func(context.Context, []PullItem) ([]qq.ForwardNode, json.RawMessage, string, error)
	// The original callback remains available to existing integrations.
	SummarizeBriefingWithOptions func(context.Context, []PullItem, PullForwardOptions) ([]qq.ForwardNode, json.RawMessage, string, error)
}
type PluginPush struct {
	IdempotencyKey string           `json:"idempotency_key"`
	TriggerKind    string           `json:"trigger_kind"`
	Title          string           `json:"title"`
	ItemCount      int              `json:"item_count"`
	Nodes          []qq.ForwardNode `json:"nodes"`
	FallbackText   string           `json:"fallback_text"`
	Summary        json.RawMessage  `json:"summary_json"`
}
type PluginPushResult struct {
	RunID     int64                  `json:"run_id"`
	State     string                 `json:"state"`
	Duplicate bool                   `json:"duplicate"`
	Report    []store.PluginDelivery `json:"delivery_report,omitempty"`
}

func ValidateExternalManifest(m store.ExternalManifest) error {
	if len(m.ChatTriggers) > 32 {
		return store.InputError("聊天指令最多 32 个")
	}
	ids := map[string]bool{}
	for _, t := range m.ChatTriggers {
		if !ValidPluginID(t.ID) || ids[t.ID] || len(t.Aliases) == 0 || len(t.Aliases) > 16 || utf8.RuneCountInString(t.Description) > 500 || strings.IndexFunc(t.Description, unicode.IsControl) >= 0 {
			return store.InputError("聊天指令 ID、别名或描述无效")
		}
		ids[t.ID] = true
		for _, a := range t.Aliases {
			if strings.TrimSpace(a) == "" || a != strings.TrimSpace(a) || utf8.RuneCountInString(a) > 80 || strings.IndexFunc(a, unicode.IsControl) >= 0 {
				return store.InputError("聊天指令别名须为不含控制字符的 1–80 字符文本")
			}
		}
	}
	if !identifier.MatchString(m.PluginID) || strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Version) == "" {
		return store.InputError("请填写有效插件 ID、名称和版本")
	}
	return nil
}
func (p PluginPush) Validate() error {
	if p.TriggerKind != "scheduled" && p.TriggerKind != "manual" {
		return store.InputError("trigger_kind 须为 scheduled/manual")
	}
	if p.ItemCount < 0 {
		return store.InputError("条目数不能为负数")
	}
	if err := (qq.ForwardRequest{Kind: "dm", TargetID: "1", IdempotencyKey: p.IdempotencyKey, Nodes: p.Nodes, FallbackText: p.FallbackText}).Validate(); err != nil {
		return store.InputError(err.Error())
	}
	if len(p.Summary) > 0 {
		var value any
		if json.Unmarshal(p.Summary, &value) != nil {
			return store.InputError("summary_json 无效")
		}
		if !textSummary(value) {
			return store.InputError("summary_json 仅能包含文本摘要，不能包含图片体")
		}
	}
	return nil
}
func textSummary(value any) bool {
	switch v := value.(type) {
	case string:
		return !strings.Contains(v, "base64://") && !strings.Contains(v, "data:image/")
	case []any:
		for _, x := range v {
			if !textSummary(x) {
				return false
			}
		}
	case map[string]any:
		for k, x := range v {
			if !textSummary(k) || !textSummary(x) {
				return false
			}
		}
	}
	return true
}
func (s *ExternalService) Push(ctx context.Context, id string, p PluginPush) (PluginPushResult, error) {
	run, duplicate, err := s.push(ctx, id, p)
	return PluginPushResult{RunID: run.ID, State: run.State, Duplicate: duplicate, Report: run.Report}, err
}

func (s *ExternalService) push(ctx context.Context, id string, p PluginPush) (store.ExternalRun, bool, error) {
	if err := p.Validate(); err != nil {
		return store.ExternalRun{}, false, err
	}
	if !qq.ID(s.AdminID).Positive() {
		return store.ExternalRun{}, false, store.InputError("需先配置管理员 QQ")
	}
	repo, err := s.Open(ctx)
	if err != nil {
		return store.ExternalRun{}, false, err
	}
	if len(p.Summary) == 0 {
		p.Summary = json.RawMessage(`{}`)
	}
	run, duplicate, err := repo.Begin(ctx, id, store.ExternalRun{TriggerKind: p.TriggerKind, IdempotencyKey: p.IdempotencyKey, Title: p.Title, ItemCount: p.ItemCount, Summary: p.Summary})
	if err != nil || duplicate {
		return run, duplicate, err
	}
	run.Report = []store.PluginDelivery{}
	run.State = "failed"
	if s.Send == nil {
		run.Error = "QQ 推送不可用"
	}
	recipients, err := repo.Recipients(ctx, id)
	if err != nil {
		run.Error = "推送目标读取失败"
	} else if s.Prepare != nil && len(p.Nodes) > 0 {
		p.Nodes, err = s.Prepare(ctx, p.Nodes)
		if err != nil {
			run.Error = "图片托管失败"
		}
	}
	if err == nil && s.Send != nil {
		recipients = append([]qq.PushRecipient{{Kind: "dm", TargetID: s.AdminID, Enabled: true}}, recipients...)
		seen := map[string]bool{}
		confirmed := 0
		partial := false
		for _, r := range recipients {
			key := r.Kind + ":" + r.TargetID
			if !r.Enabled || seen[key] {
				continue
			}
			seen[key] = true
			d := s.Send(ctx, qq.ForwardRequest{Kind: r.Kind, TargetID: r.TargetID, Nodes: p.Nodes, FallbackText: p.FallbackText})
			run.Report = append(run.Report, store.PluginDelivery{Kind: r.Kind, TargetID: r.TargetID, State: d.State, Code: d.Code, Receipt: d.Receipt, FallbackUsed: d.FallbackUsed})
			if d.State == "confirmed" {
				confirmed++
			}
			partial = partial || d.State == "partial"
		}
		if confirmed == len(run.Report) {
			run.State = "completed"
		} else if confirmed > 0 || partial {
			run.State = "partial"
		}
	}
	// Persist a terminal result even if the caller disconnected during NapCat IO.
	save, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	if err = repo.Finish(save, id, run); err != nil {
		return run, false, err
	}
	return run, false, nil
}

func ValidPluginID(id string) bool {
	return identifier.MatchString(id)
}
