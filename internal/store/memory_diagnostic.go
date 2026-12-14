package store

import (
	"context"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/telemetry"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
)

type RecallStage struct {
	Name       string        `json:"name"`
	DurationMS float64       `json:"duration_ms"`
	Candidates []memory.Fact `json:"candidates"`
}
type DiagnosticTrajectory struct {
	Role       string    `json:"role"`
	Speaker    string    `json:"speaker"`
	Body       string    `json:"body"`
	ReceivedAt time.Time `json:"received_at"`
	Track      string    `json:"track"`
	TopicID    string    `json:"topic_id"`
	InTopology bool      `json:"in_topology"`
}
type DiagnosticL2Status struct {
	RaptorEnabled     bool `json:"raptor_enabled"`
	GraphEnabled      bool `json:"graph_enabled"`
	TopicSummaryCount int  `json:"topic_summary_count"`
	RaptorNodeCount   int  `json:"raptor_node_count"`
	GraphEdgeCount    int  `json:"graph_edge_count"`
}
type RecallDiagnostic struct {
	L0Hot        []DiagnosticTrajectory `json:"l0_hot"`
	L0HotNote    string                 `json:"l0_hot_note"`
	L0           []Episode              `json:"l0"`
	L0Candidates []Episode              `json:"l0_candidates"`
	L0Note       string                 `json:"l0_note"`
	L0Total      int                    `json:"l0_total"`
	L2           []string               `json:"l2"`
	L2Status     DiagnosticL2Status     `json:"l2_status"`
	L2Note       string                 `json:"l2_note"`
	Eligible     bool                   `json:"eligible"`
	Reason       string                 `json:"reason"`
	L3           []string               `json:"l3"`
	L3Note       string                 `json:"l3_note"`
	Stages       []RecallStage          `json:"stages"`
	Facts        []memory.Fact          `json:"facts"`
	Navigation   []string               `json:"navigation"`
	DurationMS   float64                `json:"duration_ms"`
	vectorScores map[int64]float64
	pending      map[int64][]float32
}

func nonNilIDs(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}
func trajectoryBody(body string, limit int) string {
	r := []rune(body)
	return string(r[:min(len(r), limit)])
}

// Shared with PrepareContext so the sandbox includes exactly the same opening sources.
func (s *QQStore) memoryOpening(ctx context.Context, a AccessScope) ([]string, error) {
	lines := []string{}
	if err := s.readMemoryLines(ctx, &lines, personaNavigation, scopeArgs(a, ""), "画像与话题目录："); err != nil {
		return nil, err
	}
	err := s.readMemoryLines(ctx, &lines, authorizedFacts+`SELECT full_body FROM permitted WHERE fact_key='称呼' AND subject=$3 ORDER BY (thread_id=$2) DESC,revision DESC LIMIT 1`, scopeArgs(a, ""), "对方希望的称呼：")
	return lines, err
}

// DiagnoseRecall never creates a turn, updates a hit counter, or persists vectors/products.
func (s *QQStore) DiagnoseRecall(ctx context.Context, a AccessScope, query string) (d RecallDiagnostic, err error) {
	ctx, span := telemetry.Root(ctx, "admin.recall_diagnose", "admin", attribute.String("thread_id", a.Thread))
	defer func() { telemetry.End(span, err, "recall_diagnostic_failed") }()
	if s.Memory.Resolve != nil {
		services, e := s.Memory.Resolve(ctx)
		if e != nil {
			return d, e
		}
		copy := *s
		copy.Memory = services
		s = &copy
	}
	start := time.Now()
	defer func() { d.DurationMS = float64(time.Since(start).Microseconds()) / 1000 }()
	d = RecallDiagnostic{L0Hot: []DiagnosticTrajectory{}, L0: []Episode{}, L0Candidates: []Episode{}, L2: []string{}, L3: []string{}, Stages: []RecallStage{}, Facts: []memory.Fact{}, Navigation: []string{}, Reason: "好感度未达 60 分或会话不可用"}
	d.L2Status.RaptorEnabled, d.L2Status.GraphEnabled = s.Memory.Raptor, s.Memory.Graph
	d.L0HotNote, d.L0Note, d.L2Note, d.L3Note = "当前会话暂无近期对话记录", "当前会话/跨群尚无已打包的 L0 情景块（话题需满 8 条或静默 10 分钟后由日间整理自动打包）", "当前会话未通过授权，未读取结构化索引", "当前会话未通过授权，未读取开局导航"
	a.Source = s.SourceID
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_relations r JOIN threads t ON t.id=$2 WHERE r.source_id=$1 AND r.actor_id=$3 AND r.score>=60 AND t.kind=$4 AND (t.kind='group' OR t.owner_id=$3) AND t.logical_key LIKE 'qq:'||$5||':%' AND NOT EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=t.id AND g.score<0))`, a.Source, a.Thread, a.Actor, a.Kind, s.Account).Scan(&d.Eligible)
	if err != nil {
		return d, err
	}
	if !d.Eligible {
		d.L0HotNote = d.Reason
		d.L0Note = d.Reason
		d.emptyStages()
		return d, nil
	}
	d.Reason = "准入通过"
	if err = s.Pool.QueryRow(ctx, `SELECT coalesce(group_id,'') FROM threads WHERE id=$1`, a.Thread).Scan(&a.Group); err != nil {
		return d, err
	}
	d.L0Hot, err = s.diagnosticHot(ctx, a, query)
	if err != nil {
		return d, err
	}
	if len(d.L0Hot) > 0 {
		d.L0HotNote = "基于最新有效发言，复用真实聊天主轨与群聊背景查询；预览不创建新消息。"
	}
	d.L3, err = s.memoryOpening(ctx, a)
	if err != nil {
		return d, err
	}
	if len(d.L3) == 0 {
		var facts, compressed int
		err = s.Pool.QueryRow(ctx, authorizedFacts+`SELECT (SELECT count(*) FROM permitted),coalesce(max(w.compressed),0) FROM memory_watermarks w WHERE w.source_id=$1 AND w.scope_key IN(SELECT scope_key FROM permitted)`, scopeArgs(a, "")...).Scan(&facts, &compressed)
		if err != nil {
			return d, err
		}
		d.L3Note = "暂无关联画像证据（无授权事实或证据已失效）"
		if facts > 0 && compressed == 0 {
			d.L3Note = "尚未执行首次记忆压缩，可前往后台任务点击「记忆整理」立即生成"
		}
	} else {
		d.L3Note = fmt.Sprintf("已读取 %d 条画像/称呼，遵循当前会话可见性。", len(d.L3))
	}
	err = s.Pool.QueryRow(ctx, authorizedFacts+`SELECT
 (SELECT count(*) FROM topic_summaries d`+validProduct+`),
 (SELECT count(*) FROM raptor_summary_nodes d`+validProduct+`),
 (SELECT count(*) FROM memory_graph_edges d`+validProduct+`)`, scopeArgs(a, "")...).Scan(&d.L2Status.TopicSummaryCount, &d.L2Status.RaptorNodeCount, &d.L2Status.GraphEdgeCount)
	if err != nil {
		return d, err
	}
	if err = s.Pool.QueryRow(ctx, `SELECT count(*)`+permittedEpisodeScope, a.Source, a.Thread, a.Actor, a.Kind).Scan(&d.L0Total); err != nil {
		return d, err
	}
	if memory.Greeting(query) {
		d.Reason = "寒暄只读取 L3，跳过向量与重排"
		d.L2Note = d.indexNote() + "；寒暄不执行 L2 检索。"
		if d.L0Total > 0 {
			d.L0Note = fmt.Sprintf("库内共 %d 条授权情景；寒暄不执行情景检索。", d.L0Total)
		}
		d.emptyStages()
		return d, nil
	}
	epoch, e := currentMemory(ctx, s.Pool, a, false)
	if e != nil {
		return d, e
	}
	var vector []float32
	d.Facts, d.Navigation, err = s.recallMode(ctx, a, query, epoch, &d, &vector)
	if err != nil {
		return d, err
	}
	d.L2 = append(d.L2, d.Navigation...)
	d.L2Note = d.indexNote()
	if len(d.L2) > 0 {
		d.L2Note += fmt.Sprintf("；命中 %d 条索引线索。", len(d.L2))
	} else {
		d.L2Note += "；未命中与当前查询、向量空间、水位及授权证据相符的索引。话题摘要还需与命中 L1 卡片有证据交集。"
	}
	d.L0, err = s.recallEpisodes(ctx, a, query, vector, &d)
	if err != nil {
		return d, err
	}
	if d.L0Total > 0 {
		d.L0Note = fmt.Sprintf("库内共 %d 条授权候选情景，命中 %d 条；同会话 ≥0.35 / 跨群参与 ≥0.40 / 跨群未参与 ≥0.58，未入选项受语义门槛或配额过滤。", d.L0Total, len(d.L0))
	}
	return d, nil
}
func (d *RecallDiagnostic) emptyStages() {
	for _, name := range []string{"前置准入过滤", "BM25", "向量", "RRF", "Reranker"} {
		d.Stages = append(d.Stages, RecallStage{Name: name, Candidates: []memory.Fact{}})
	}
}
func (d RecallDiagnostic) indexNote() string {
	state := func(name string, enabled bool, count int, unit string) string {
		if !enabled {
			return name + " 已关闭"
		}
		if count == 0 {
			return name + " 已开启但尚未构建" + unit + "，请执行一次记忆整理"
		}
		return fmt.Sprintf("%s 已开启（%d %s）", name, count, unit)
	}
	return strings.Join([]string{state("RAPTOR", d.L2Status.RaptorEnabled, d.L2Status.RaptorNodeCount, "树节点"), state("Graph", d.L2Status.GraphEnabled, d.L2Status.GraphEdgeCount, "关系边"), fmt.Sprintf("授权话题摘要 %d 条", d.L2Status.TopicSummaryCount)}, "；")
}
func (s *QQStore) diagnosticHot(ctx context.Context, a AccessScope, query string) ([]DiagnosticTrajectory, error) {
	t := &Turn{Thread: a.Thread, Message: qq.Message{Kind: a.Kind, Actor: a.Actor, Group: a.Group, Text: query}}
	err := s.Pool.QueryRow(ctx, `SELECT e.id::text,e.seq,e.received_at,coalesce(q.reply_to_message_id,''),q.sender_name,coalesce(tm.topic_id::text,''),coalesce(tm.quoted_event_id::text,''),coalesce(tm.quoted_action_id::text,'')
 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND e.kind='qq_message' AND (btrim(coalesce(c.text_body,q.text_body))<>'' OR coalesce(c.segments,q.segments) @> '[{"type":"image"}]')
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 AND (NOT EXISTS(SELECT FROM event_assignments x WHERE x.event_id=e.id AND x.handler<>'chat') OR EXISTS(SELECT FROM tickets k JOIN actions a ON a.ticket_id=k.id JOIN outbox o ON o.action_id=a.id WHERE k.origin_event_id=e.id AND k.workflow='chat.lookup.v1' AND o.status='confirmed'))
 ORDER BY e.seq DESC LIMIT 1`, a.Source, a.Thread, a.Actor).Scan(&t.Event, &t.Watermark, &t.received, &t.Message.ReplyID, &t.Message.DisplayName, &t.topic.topicID, &t.topic.eventID, &t.topic.actionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return []DiagnosticTrajectory{}, nil
	}
	if err != nil {
		return nil, err
	}
	// Preview confirmed replies without advancing into another person's next event.
	hot, err := s.readChatHistory(ctx, t, 0, true)
	if err != nil {
		return nil, err
	}
	result := hot.trajectories
	for i := range result {
		if result[i].Speaker == "" {
			if result[i].Role == "assistant" {
				result[i].Speaker = "星奈"
			} else {
				result[i].Speaker = t.Message.DisplayName
				if result[i].Speaker == "" {
					result[i].Speaker = a.Actor
				}
			}
		}
	}
	if a.Kind == "group" {
		ambient, e := s.groupAmbientRows(ctx, t, hot)
		if e != nil {
			return nil, e
		}
		result = append(result, ambient...)
	}
	return result, nil
}
