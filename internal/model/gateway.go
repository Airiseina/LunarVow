// Package model owns role selection, call budgets and usage. Provider SDKs stay in adapters.
package model

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
	prompts "lunarvow/internal/prompt"
	"lunarvow/internal/rsi"
	"lunarvow/internal/task"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/digest"
)

const PersonalityVersion = prompts.DefaultVersion
const Personality = prompts.DefaultCore

var Roles = []string{"chat", "router", "summary", "memory_extract", "vision", "critic", "digest"}

func OptionalRole(role string) bool {
	return role == "vision" || role == "critic" || role == "digest" || role == "router"
}

type Style struct {
	Revision int64
	Body     string
}
type StyleSource interface {
	ActiveStyle(context.Context) (Style, error)
}

var providerName = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")
var modelName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_./:@-]{0,127}$")

type Target struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Path     string `json:"path,omitempty"`
}
type Bindings map[string]Target
type Revision struct {
	ID       int64
	Bindings Bindings
	Probed   bool
}
type Message struct {
	Role, Text, ImageData, Speaker, EventID, Kind string
	OriginalText                                  string
	Timestamp                                     time.Time
	Images                                        []string
	Context                                       *ChatContext
}
type Usage struct{ Input, Output, Total int }
type Result struct {
	Text           string
	Usage          *Usage
	HTTPStatus     int
	FinishReason   string
	ReasoningChars int
}
type Call struct {
	Lane                               string // Separate low-frequency profile/qzone slots; not a model purpose.
	EventID                            string
	TraceID, Operation                 string
	Revision                           int64
	TurnID, Role, Purpose, Personality string
	Target                             Target
	Attempt                            int
}
type Record struct {
	ID int64
	Call
	State, Code string
	Usage       *Usage
	Started     time.Time
	Finished    *time.Time
	HTTPStatus  int
	ErrorDetail string
}
type CallOutcome struct {
	Code        string
	Usage       *Usage
	HTTPStatus  int
	ErrorDetail string
}
type Ledger interface {
	Active(context.Context) (Revision, error)
	StartCall(context.Context, Call) (int64, error)
	FinishCall(context.Context, int64, CallOutcome) error
}
type Adapter interface {
	Generate(context.Context, Target, []Message, int) (Result, error)
}
type Failure struct {
	Code  string
	Retry bool
}

func (e Failure) Error() string { return e.Code }
func Code(err error) string {
	var f Failure
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &f):
		return f.Code
	default:
		return "unavailable"
	}
}

type ProviderSource interface {
	Resolve(context.Context, string) (Provider, error)
	Names(context.Context) (map[string]bool, error)
}

var BindingRoles = append(append([]string{}, Roles...), "embedding", "reranker")

type Gateway struct {
	Budgets         Budgets
	ChatSampling    Sampling
	Providers       ProviderSource
	Retrieval       func(context.Context, string, Target) (retriever.Remote, error)
	ledger          Ledger
	adapter         Adapter
	defaults        Bindings
	providers       map[string]bool
	roleSlots       map[string]chan struct{}
	laneSlots       map[string]map[string]chan struct{}
	digestWorker    *digest.Worker
	roleConcurrency int
	Styles          StyleSource
	Personas        PersonaSource
	PublicInterests func(context.Context) ([]string, error)
}

// Budgets can be partially specified; zero fields retain the standard defaults.
type Budgets struct {
	StickerVisionMaxTokens   int
	StickerVisionAttempts    int
	StickerVisionTimeout     time.Duration
	CriticMaxTokens          int
	CriticTimeout            time.Duration
	ChatMaxTokens            int
	MemoryExtractMaxTokens   int
	MemoryTransformMaxTokens int
	MemoryTransformTimeout   time.Duration
	RouteMaxTokens           int
}

func (b Budgets) defaults() Budgets {
	if b.StickerVisionMaxTokens == 0 {
		b.StickerVisionMaxTokens = 2048
	}
	if b.StickerVisionAttempts == 0 {
		b.StickerVisionAttempts = 1
	}
	if b.StickerVisionTimeout == 0 {
		b.StickerVisionTimeout = 90 * time.Second
	}
	if b.ChatMaxTokens == 0 {
		b.ChatMaxTokens = 2048
	}
	if b.MemoryExtractMaxTokens == 0 {
		b.MemoryExtractMaxTokens = 2048
	}
	if b.MemoryTransformMaxTokens == 0 {
		b.MemoryTransformMaxTokens = 4096
	}
	if b.MemoryTransformTimeout == 0 {
		b.MemoryTransformTimeout = 45 * time.Second
	}
	if b.RouteMaxTokens == 0 {
		b.RouteMaxTokens = 1024
	}
	return b
}

// Options configures independent role pools. Zero retains five calls per role.
type Options struct{ RoleConcurrency int }

func New(l Ledger, a Adapter, defaults Bindings, providers map[string]bool) *Gateway {
	g, _ := NewWithOptions(l, a, defaults, providers, Options{})
	return g
}
func NewWithOptions(l Ledger, a Adapter, defaults Bindings, providers map[string]bool, options Options) (*Gateway, error) {
	n, err := digest.Concurrency(options.RoleConcurrency)
	if err != nil {
		return nil, err
	}
	worker, err := digest.New(n, digest.QueueCapacity)
	if err != nil {
		return nil, err
	}
	g := &Gateway{ledger: l, adapter: a, defaults: defaults, providers: providers, roleConcurrency: n, digestWorker: worker,
		roleSlots: map[string]chan struct{}{}, laneSlots: map[string]map[string]chan struct{}{}}
	for _, role := range Roles {
		g.roleSlots[role] = make(chan struct{}, n)
	}
	g.laneSlots["gateway_dm"] = map[string]chan struct{}{"chat": make(chan struct{}, max(2, n-2))}
	// Low-frequency work retains isolated lanes, separately for each model role.
	for _, lane := range []string{"profile", "qzone", "sticker"} {
		g.laneSlots[lane] = map[string]chan struct{}{}
		for _, role := range Roles {
			g.laneSlots[lane][role] = make(chan struct{}, 1)
		}
	}
	return g, nil
}
func (g *Gateway) RoleConcurrency() int {
	if g.roleConcurrency == 0 {
		return digest.DefaultConcurrency
	}
	return g.roleConcurrency
}

// SubmitDigest queues public article/video parsing alongside plugin and life-feed
// jobs. Callbacks must honor ctx and must not load personal conversation memory.
func (g *Gateway) SubmitDigest(ctx context.Context, work func(context.Context) (string, error)) (string, error) {
	return g.digestWorker.Submit(ctx, work)
}
func (g *Gateway) Shutdown(ctx context.Context) error { return g.digestWorker.Shutdown(ctx) }

func RouterTarget(b Bindings) Target {
	t := b["router"]
	if t.Provider == "" || t.Provider == "disabled" || t.Model == "" {
		return b["summary"]
	}
	return t
}

// DigestTarget follows summary for legacy revisions and disabled optional bindings.
func DigestTarget(bindings Bindings) Target {
	t := bindings["digest"]
	if t.Provider == "disabled" || t.Provider == "" || t.Model == "" {
		return bindings["summary"]
	}
	return t
}
func Uniform(t Target) Bindings {
	b := Bindings{}
	for _, r := range Roles {
		if !OptionalRole(r) || r == "router" {
			b[r] = t
		}
	}
	return b
}
func ValidProviderName(s string) bool { return providerName.MatchString(s) }
func (g *Gateway) HasProvider(ctx context.Context, name string) bool {
	if g.Providers != nil {
		names, err := g.Providers.Names(ctx)
		return err == nil && names[name]
	}
	return g.providers[name]
}
func (g *Gateway) Validate(b Bindings) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return g.ValidateContext(ctx, b)
}
func (g *Gateway) ValidateContext(ctx context.Context, b Bindings) bool {
	providers := g.providers
	if g.Providers != nil {
		var err error
		providers, err = g.Providers.Names(ctx)
		if err != nil {
			return false
		}
	}
	if len(b) < 3 || len(b) > len(BindingRoles) {
		return false
	}
	for role := range b {
		if !slices.Contains(BindingRoles, role) {
			return false
		}
	}
	for _, role := range BindingRoles {
		t := b[role]
		optional := OptionalRole(role) || role == "embedding" || role == "reranker"
		if optional && (t == (Target{}) || t == (Target{Provider: "disabled"}) || ((role == "embedding" || role == "reranker") && t.Provider == "")) {
			continue
		}
		if !providers[t.Provider] || !modelName.MatchString(t.Model) {
			return false
		}
		if t.Path != "" {
			u, err := url.Parse(t.Path)
			if err != nil || u.IsAbs() || u.Host != "" {
				return false
			}
		}
	}
	return true
}
func (g *Gateway) Active(ctx context.Context) (Revision, error) {
	r, err := g.ledger.Active(ctx)
	if err == nil {
		if r.ID == 0 {
			r.Bindings = g.defaults
		}
		r.Bindings = maps.Clone(r.Bindings)
		if r.Bindings == nil {
			r.Bindings = Bindings{}
		}
		for _, role := range Roles {
			if OptionalRole(role) {
				if _, ok := r.Bindings[role]; !ok {
					t := g.defaults[role]
					if role == "digest" || role == "router" {
						t = Target{}
					} // Old revisions follow their own summary binding.
					if t.Model == "" {
						t = Target{Provider: "disabled"}
					}
					r.Bindings[role] = t
				}
			}
		}
	}
	return r, err
}
func (g *Gateway) Chat(ctx context.Context, id string, messages []Message, stillActive func(context.Context) bool) (string, error) {
	r, err := g.Active(ctx)
	if err != nil {
		return "", Failure{Code: "ledger_unavailable"}
	}
	persona, err := g.ActivePersona(ctx)
	if err != nil {
		return "", err
	}
	styleBody, version := "", persona.Version
	externalDM := len(messages) > 0 && messages[0].Context != nil && messages[0].Context.EventKind == "gateway_dm"
	if g.Styles != nil && !externalDM {
		if style, e := g.Styles.ActiveStyle(ctx); e == nil && style.Body != "" {
			styleBody = style.Body
			version += "+rsi:" + strconv.FormatInt(style.Revision, 10)
		}
	}
	operation, eventID := "chat.reply", ""
	for _, m := range messages {
		if m.Context == nil {
			continue
		}
		eventID = m.Context.EventID
		switch {
		case m.Context.EventKind == "gateway_dm":
			// Gateway DMs have an event but no QQ turns row.
			operation, id = "chat.gateway_dm", ""
		case m.Context.EventKind == "qq_schedule_fire":
			operation = "chat.schedule"
		case m.Context.EventKind == "qq_group_open":
			operation = "chat.group_open"
		case m.Context.Proactive && m.Context.Group:
			operation = "chat.proactive_group"
		case m.Context.Proactive:
			operation = "chat.proactive_dm"
		}
		break
	}
	messages = AssembleChat(persona, styleBody, messages)
	role := "chat"
	for _, m := range messages {
		if (m.ImageData != "" || len(m.Images) > 0) && r.Bindings["vision"].Model != "" && g.HasProvider(ctx, r.Bindings["vision"].Provider) {
			role = "vision"
			break
		}
	}
	timeout := 18 * time.Second
	if role == "vision" {
		timeout = 65 * time.Second
	}
	lane := ""
	if externalDM {
		lane = "gateway_dm"
	}
	result, err := g.generate(ctx, Call{Lane: lane, Operation: operation, EventID: eventID, Revision: r.ID, TurnID: id, Role: role, Purpose: "chat", Personality: version, Target: r.Bindings[role]}, messages, g.Budgets.defaults().ChatMaxTokens, 2, timeout, stillActive)
	return result.Text, err
}
func (g *Gateway) Probe(ctx context.Context, r Revision, t Target, role string) error {
	_, err := g.ProbeDetailed(ctx, r, t, role)
	return err
}

type ProbeResult struct {
	Role       string    `json:"role"`
	Target     Target    `json:"target"`
	State      string    `json:"state"`
	Message    string    `json:"message"`
	DurationMS int64     `json:"duration_ms"`
	At         time.Time `json:"at"`
	Usage      *Usage    `json:"usage,omitempty"`
	Dimension  int       `json:"dimension,omitempty"`
}

func (g *Gateway) ProbeDetailed(ctx context.Context, r Revision, t Target, role string) (probe ProbeResult, probeErr error) {
	ctx, span := telemetry.Root(ctx, "admin.model_probe", "admin", attribute.String("operation", "admin.probe."+role))
	defer func() { telemetry.End(span, probeErr, Code(probeErr)) }()
	if role == "embedding" || role == "reranker" {
		return g.probeRetrieval(ctx, t, role)
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := g.generate(ctx, Call{Operation: "admin.probe." + role, Revision: r.ID, Role: role, Purpose: "probe", Target: t}, []Message{{Role: "user", Text: "Reply with OK."}}, 128, 1, 15*time.Second, nil)
	out := ProbeResult{Role: role, Target: t, State: "ok", Message: "连接并生成正文成功", DurationMS: time.Since(start).Milliseconds(), At: time.Now(), Usage: res.Usage}
	if err != nil {
		out.State = Code(err)
		out.Message = "连接失败：" + Code(err)
	} else if strings.TrimSpace(res.Text) == "" {
		out.State = "reasoning_only"
		out.Message = "可连接（思考截断无正文）"
	}
	return out, err
}

func (g *Gateway) PluginChat(ctx context.Context, text string, permitted func(context.Context) bool) (string, error) {
	r, err := g.Active(ctx)
	if err != nil {
		return "", Failure{Code: "ledger_unavailable"}
	}
	result, err := g.generate(ctx, Call{Operation: "plugin.chat", Revision: r.ID, Role: "chat", Purpose: "plugin", Target: r.Bindings["chat"]},
		[]Message{{Role: "user", Text: text}}, 32, 1, 5*time.Second, permitted)
	return result.Text, err
}

func (g *Gateway) StickerVisionTimeout() time.Duration {
	if g == nil {
		return 90 * time.Second
	}
	return g.Budgets.defaults().StickerVisionTimeout
}

func (g *Gateway) MemoryTransformTimeout() time.Duration {
	if g == nil {
		return 45 * time.Second
	}
	return g.Budgets.defaults().MemoryTransformTimeout
}

func (g *Gateway) StickerTag(ctx context.Context, image string, permitted func(context.Context) bool) (string, error) {
	r, err := g.Active(ctx)
	if err != nil {
		return "", err
	}
	target := r.Bindings["vision"]
	if target.Model == "" || !g.HasProvider(ctx, target.Provider) {
		return "", Failure{Code: "disabled"}
	}
	persona, err := g.ActivePersona(ctx)
	if err != nil {
		return "", err
	}
	prompt := prompts.Vision
	var interests []string
	if g.PublicInterests != nil {
		interests, err = g.PublicInterests(ctx)
		if err != nil {
			return "", Failure{Code: "ledger_unavailable"}
		}
	}
	data, _ := json.Marshal(interests)
	if strings.TrimSpace(persona.VisionTaste) != "" {
		prompt += "\n人设审美：" + persona.VisionTaste
	}
	prompt += "\n当前公开兴趣：" + string(data)
	result, err := g.generate(ctx, Call{Operation: "sticker.vision_tag", Lane: "sticker", Revision: r.ID, Role: "vision", Purpose: "vision",
		Target: target, Personality: persona.Version}, []Message{{Role: "system", Kind: "system", Text: prompt}, {Role: "user", Kind: "context", Text: prompts.VisionUser, ImageData: image}}, g.Budgets.defaults().StickerVisionMaxTokens, g.Budgets.defaults().StickerVisionAttempts, g.Budgets.defaults().StickerVisionTimeout, permitted)
	return result.Text, err
}
func (g *Gateway) ExtractNote(ctx context.Context, event, source string, permitted func(context.Context) bool) (memory.Note, bool, error) {
	d, err := g.AnalyzeMemory(ctx, event, memory.Input{Text: source}, permitted)
	if err != nil || d.Action != "upsert" {
		return memory.Note{}, false, err
	}
	n := memory.Describe(d.Key, d.Value, event)
	n.Public = d.Visibility == "chat_shareable"
	return n, true, nil
}

func (g *Gateway) AnalyzeMemory(ctx context.Context, event string, input memory.Input, permitted func(context.Context) bool) (memory.Decision, error) {
	source := input.Text
	if !memory.CanClassify(source) || (permitted != nil && !permitted(ctx)) {
		return memory.Decision{Action: "none"}, nil
	}
	r, err := g.Active(ctx)
	if err != nil {
		return memory.Decision{}, err
	}
	t := r.Bindings["memory_extract"]
	if t.Provider == "mock" {
		return memory.LocalDecision(input), nil
	}
	prompt := prompts.AnalyzeMemory
	raw, _ := json.Marshal(input)
	budgets := g.Budgets.defaults()
	call := Call{Operation: "memory.extract", Revision: r.ID, EventID: event, Role: "memory_extract", Purpose: "memory", Target: t}
	msgs := []Message{{Role: "system", Text: prompt}, {Role: "user", Text: string(raw)}}
	var d memory.Decision
	validate := func(text string) error {
		var parseErr error
		d, parseErr = memory.ParseDecision(text, input)
		if parseErr != nil || d.ParseWarning != "" {
			reason := d.ParseWarning
			if parseErr != nil {
				reason = parseReason(parseErr)
			}
			slog.WarnContext(ctx, "记忆提炼解析诊断", "code", "invalid_memory_decision", "reason", reason, "output_len", len(text))
		}
		return parseErr
	}
	_, err = g.generate(ctx, call, msgs, budgets.MemoryExtractMaxTokens, 2, budgets.MemoryTransformTimeout, permitted, validate)
	if Code(err) == "empty_response" && ctx.Err() == nil && (permitted == nil || permitted(ctx)) {
		_, err = g.generate(ctx, call, msgs, budgets.MemoryExtractMaxTokens, 1, budgets.MemoryTransformTimeout, permitted, validate)
	}
	if err != nil {
		return memory.Decision{}, err
	}
	return d, nil
}
func (g *Gateway) Route(ctx context.Context, event, text string, permitted func(context.Context) bool) (task.Decision, error) {
	return g.route(ctx, event, text, permitted, false)
}
func (g *Gateway) RouteGateway(ctx context.Context, event, text string, permitted func(context.Context) bool) (task.Decision, error) {
	return g.route(ctx, event, text, permitted, true)
}
func (g *Gateway) route(ctx context.Context, event, text string, permitted func(context.Context) bool, external bool) (task.Decision, error) {
	r, err := g.Active(ctx)
	if err != nil {
		return task.Decision{}, Failure{Code: "ledger_unavailable"}
	}
	target := RouterTarget(r.Bindings)
	if target.Provider == "mock" {
		return task.Decision{Kind: "chat"}, nil
	}
	instruction := prompts.Route
	if task.MayNeedVideoFeed(text) {
		instruction += ` 用户想看B站热门榜或首页推荐时，优先输出 {"kind":"video_feed","feed":"popular"} 或 {"kind":"video_feed","feed":"recommend"}。`
	}
	if external {
		instruction += "\n若明确要求发送或分享视频（含发我QQ、就在B站发等省略说法），额外允许输出 " + `{"kind":"video_forward"}`
	}
	in := []Message{{Role: "system", Text: instruction}, {Role: "user", Text: prompts.Block("user_message", "qq_user", "untrusted", task.Text(text))}}
	got, err := g.generate(ctx, Call{Operation: "route.lookup_decision", Revision: r.ID, EventID: event, Role: "router", Purpose: "route", Target: target}, in, g.Budgets.defaults().RouteMaxTokens, 1, 12*time.Second, permitted)
	if err != nil {
		return task.Decision{}, err
	}
	if task.MayNeedVideoFeed(text) {
		var decision task.Decision
		if json.Unmarshal([]byte(got.Text), &decision) == nil && decision.Kind == "video_feed" && (decision.Feed == "popular" || decision.Feed == "recommend") {
			return decision, nil
		}
	}
	if external {
		var decision task.Decision
		if json.Unmarshal([]byte(got.Text), &decision) == nil && decision.Kind == "video_forward" {
			return task.Decision{Kind: "video_forward"}, nil
		}
	}
	d, valid := task.ValidateDecision(got.Text)
	if !valid {
		return task.Decision{}, Failure{Code: "invalid_route_decision"}
	}
	return d, nil
}
func (g *Gateway) generate(ctx context.Context, c Call, in []Message, maxTokens, maxAttempts int, timeout time.Duration, stillActive func(context.Context) bool, validate ...func(string) error) (result Result, callErr error) {
	ctx, span := startCall(ctx, c, in, maxTokens, timeout)
	var final CallOutcome
	defer func() {
		if callErr != nil {
			if final.Code == "" {
				final.Code = Code(callErr)
			}
			telemetry.Fail(span, final.Code, final.ErrorDetail)
		}
		span.End()
	}()
	if sc := span.SpanContext(); sc.IsValid() {
		c.TraceID = sc.TraceID().String()
	}
	if c.Target.Provider == "disabled" {
		return Result{}, Failure{Code: "disabled"}
	}
	if !g.HasProvider(ctx, c.Target.Provider) {
		return Result{}, Failure{Code: "provider_unavailable"}
	}
	slots := g.roleSlots[c.Role]
	if lane := g.laneSlots[c.Lane]; lane[c.Role] != nil {
		slots = lane[c.Role]
	}
	if c.Purpose == "probe" {
		slots = make(chan struct{}, 1)
	}
	waiting := time.Now()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		span.SetAttributes(attribute.Int64("slot_wait_ms", time.Since(waiting).Milliseconds()))
		return Result{}, ctx.Err()
	}
	span.SetAttributes(attribute.Int64("slot_wait_ms", time.Since(waiting).Milliseconds()))
	for i := 1; i <= maxAttempts; i++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if stillActive != nil && !stillActive(ctx) {
			return Result{}, context.Canceled
		}
		c.Attempt = i
		res, outcome, err := g.attempt(ctx, c, in, maxTokens, timeout, validate)
		var f Failure
		if !errors.As(err, &f) || !f.Retry || i == maxAttempts {
			final = outcome
			return res, err
		}
		timer := time.NewTimer(400 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Result{}, ctx.Err()
		case <-timer.C:
		}
	}
	return Result{}, Failure{Code: "unavailable"}
}
func (g *Gateway) attempt(ctx context.Context, c Call, in []Message, maxTokens int, timeout time.Duration, validate []func(string) error) (Result, CallOutcome, error) {
	ctx, span := telemetry.Start(ctx, "llm.attempt", append(modelFields(c), attribute.Int("attempt", c.Attempt))...)
	defer span.End()
	db, cancel := context.WithTimeout(ctx, 2*time.Second)
	id, err := g.ledger.StartCall(db, c)
	cancel()
	if err != nil {
		telemetry.Fail(span, "ledger_unavailable", "StartCall")
		return Result{}, CallOutcome{}, Failure{Code: "ledger_unavailable"}
	}
	span.SetAttributes(attribute.Int64("model_call_id", id))
	started := time.Now()
	slog.InfoContext(ctx, "模型调用开始", "role", c.Role, "provider", c.Target.Provider, "model", c.Target.Model, "purpose", c.Purpose, "turn", c.TurnID, "event", c.EventID)
	attempt, cancel := context.WithTimeout(ctx, timeout)
	var res Result
	if c.Purpose == "rsi" && c.Target.Provider == "mock" {
		var input rsi.Input
		_ = json.Unmarshal([]byte(in[len(in)-1].Text), &input)
		var raw []byte
		if c.TurnID != "" {
			verdict := "allow"
			if input.Signal == "negative" {
				verdict = "suppress"
			}
			raw, _ = json.Marshal(map[string]string{"verdict": verdict})
		} else {
			if c.EventID == "" {
				raw, _ = json.Marshal(rsi.StyleDraft{Body: rsi.MockAdvice, Generic: true})
			} else {
				raw, _ = json.Marshal(rsi.Mock(input))
			}
		}
		res = Result{Text: string(raw), Usage: &Usage{}}
	} else {
		if adapter, ok := g.adapter.(SamplingAdapter); ok && c.Purpose == "chat" {
			res, err = adapter.GenerateWithOptions(attempt, c.Target, in, maxTokens, g.ChatSampling)
		} else {
			res, err = g.adapter.Generate(attempt, c.Target, in, maxTokens)
		}
	}
	cancel()
	if c.Purpose == "probe" && Code(err) == "empty_response" && res.Usage != nil && res.Usage.Total > 0 {
		err = nil
	}
	parse := ""
	if err == nil {
		outputLimit := 1200
		if c.Purpose == "plugin" {
			outputLimit = 48000
		} else if c.Purpose == "rsi" || c.Purpose == "memory" {
			outputLimit = 8192
		}
		res.Text = truncate(strings.TrimSpace(res.Text), outputLimit)
		if res.Text == "" && !(c.Purpose == "probe" && res.Usage != nil && res.Usage.Total > 0) {
			err = Failure{Code: "empty_response"}
		} else if c.Purpose == "route" {
			if _, valid := task.ValidateDecision(res.Text); !valid {
				parse = "invalid route decision schema or unsupported decision"
				err = Failure{Code: "invalid_route_decision"}
			}
		} else if c.Purpose == "rsi" {
			var invalid error
			if c.Lane == "style_mine" {
				_, invalid = rsi.ParseHumanStyle(res.Text)
			} else if c.TurnID != "" {
				_, invalid = rsi.Suppress(res.Text)
			} else if c.EventID == "" {
				_, invalid = rsi.ParseStyle(res.Text)
			} else {
				_, invalid = rsi.Parse(res.Text)
			}
			if invalid != nil {
				slog.WarnContext(ctx, "RSI 评判解析诊断", "code", "invalid_rsi_assessment", "output_len", len(res.Text))
				parse = parseReason(invalid)
				err = Failure{Code: "invalid_rsi_assessment"}
			}
		}
	}
	for _, check := range validate {
		if err != nil {
			break
		}
		if invalid := check(res.Text); invalid != nil {
			parse = parseReason(invalid)
			err = invalid
			if c.Operation == "memory.extract" {
				err = Failure{Code: "invalid_memory_decision"}
			}
		}
	}
	outcome := observeAttempt(span, res, err, parse)
	db, cancel = context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	auditErr := g.ledger.FinishCall(db, id, outcome)
	cancel()
	if auditErr != nil {
		telemetry.Fail(span, "ledger_unavailable", "FinishCall")
		return Result{}, CallOutcome{}, Failure{Code: "ledger_unavailable"}
	}
	inputTokens, outputTokens := 0, 0
	if res.Usage != nil {
		inputTokens = res.Usage.Input
		outputTokens = res.Usage.Output
	}
	slog.InfoContext(ctx, "模型调用完成", "role", c.Role, "purpose", c.Purpose, "operation", c.Operation, "duration_ms", time.Since(started).Milliseconds(), "input_tokens", inputTokens, "output_tokens", outputTokens, "code", outcome.Code)

	return res, outcome, err
}
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func memoryRole(kind string) string {
	if kind == "graph" {
		return "memory_extract"
	}
	return "summary"
}

// CheckMemoryModel avoids paid embeddings when a nightly summary cannot be generated.
func (g *Gateway) CheckMemoryModel(ctx context.Context, kind string) error {
	r, err := g.Active(ctx)
	if err != nil {
		return err
	}
	target := r.Bindings[memoryRole(kind)]
	if target.Provider == "disabled" || !g.HasProvider(ctx, target.Provider) {
		return Failure{Code: "provider_unavailable"}
	}
	return nil
}

// TransformMemory uses the active lightweight binding and the same call ledger as chat.
func (g *Gateway) TransformMemory(ctx context.Context, kind, input string, permitted func(context.Context) bool) (string, error) {
	prompt, ok := prompts.MemoryTransform(kind)
	if !ok {
		return "", Failure{Code: "invalid_memory_operation"}
	}
	r, err := g.Active(ctx)
	if err != nil {
		return "", err
	}
	role := memoryRole(kind)
	target := r.Bindings[role]
	if target.Provider == "mock" {
		if !permitted(ctx) {
			return "", context.Canceled
		}
		if kind == "graph" {
			return "[]", nil
		}
		return truncate(input, 700), nil
	}
	messages := []Message{{Role: "system", Text: prompt}, {Role: "user", Text: prompts.TransformInput(kind, truncate(input, 12000))}}
	budgets := g.Budgets.defaults()
	call := Call{Operation: "memory.transform." + kind, Revision: r.ID, Role: role, Purpose: "memory", Target: target}
	out, err := g.generate(ctx, call, messages, budgets.MemoryTransformMaxTokens, 1, budgets.MemoryTransformTimeout, permitted)
	if Code(err) == "empty_response" && ctx.Err() == nil && (permitted == nil || permitted(ctx)) {
		out, err = g.generate(ctx, call, messages, budgets.MemoryTransformMaxTokens, 1, budgets.MemoryTransformTimeout, permitted)
	}
	return out.Text, err
}
