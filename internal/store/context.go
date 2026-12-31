package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/memory/compression"
	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

func (s *QQStore) MemoryCurrent(ctx context.Context, thread, subject string, epoch int64) bool {
	current, err := currentMemory(ctx, s.Pool, AccessScope{Source: s.SourceID, Thread: thread, Actor: subject}, false)
	return err == nil && current == epoch
}

// PrepareContext separates authorized background, real dialogue and turn evidence.
func (s *QQStore) PrepareContext(ctx context.Context, t *Turn) ([]model.Message, error) {
	if t.EventKind == "qq_group_open" || t.EventKind == "qq_schedule_fire" {
		return s.scheduledContext(ctx, t)
	}
	if s.Memory.Resolve != nil {
		services, err := s.Memory.Resolve(ctx)
		if err != nil {
			return nil, err
		}
		copy := *s
		copy.Memory = services
		return copy.PrepareContext(ctx, t)
	}
	scope := s.scope(t.Thread, t.Message)
	scope.Event = t.Event
	epoch, err := currentMemory(ctx, s.Pool, scope, false)
	if err != nil {
		return nil, err
	}
	t.MemoryEpoch = epoch
	eligible, err := s.memoryEligible(ctx, s.Pool, t.Event)
	if err != nil {
		return nil, err
	}
	hot, err := s.readChatHistory(ctx, t, 0)
	if err != nil {
		return nil, err
	}
	followup := ""
	dmOpen := t.Proactive && t.Message.Kind == "dm"
	session := &model.ChatContext{EventID: t.Event, EventKind: t.EventKind, Group: t.Message.Kind == "group", Proactive: t.Proactive, ActorName: hot.triggerSpeaker}
	if session.ActorName == "" {
		session.ActorName = t.Message.DisplayName
	}
	err = s.Pool.QueryRow(ctx, `SELECT coalesce((SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2),5),
 coalesce((SELECT score FROM qq_group_activity WHERE thread_id=$3),5),
 coalesce((SELECT sender_is_friend FROM qq_messages WHERE event_id=$4),false)`, s.SourceID, t.Message.Actor, t.Thread, t.Event).Scan(&session.ActorScore, &session.Score, &session.ActorFriend)
	if err != nil {
		return nil, err
	}
	if !session.Group {
		session.Score = session.ActorScore
	}
	var dynamic []model.Message
	add := func(tag, source, trust, body string) {
		if body != "" {
			dynamic = append(dynamic, model.Message{Role: "user", Kind: "context", Text: prompt.Background(tag, source, trust, body)})
		}
	}
	status, err := s.buildStatusBar(ctx, t, session, hot)
	if err != nil {
		return nil, err
	}
	add("turn_state", "runtime", "system_data", status)
	if isPokeMessage(t.Message) {
		add("turn_state", "runtime", "system_data", "对方刚刚戳了戳你（类似轻拍喊你）。如果紧接着正在聊的话题，就结合上下文自然回应；如果没上下文或对方只是突然戳一下，直接极简回一句“干嘛”“戳我干啥”“？”之类即可。")
	}
	if dmOpen {
		if err = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND score>=60 AND NOT proactive_optout)`, s.SourceID, scope.Actor).Scan(&eligible); err != nil {
			return nil, err
		}
		if !eligible {
			return nil, nil
		}
		if err = s.Pool.QueryRow(ctx, `SELECT coalesce((SELECT CASE WHEN source_kind='qzone_feed' THEN '你刚才刷 QQ 空间看到对方不久前发了条动态（'||context_summary||'），顺口自然地发条私聊聊两句，像朋友随手刷到那样轻松，不要像刻意监控或逐字复述原文。' ELSE '回访主题：'||topic||'。由头：'||context_summary END FROM proactive_followups f WHERE f.source_id=$1 AND f.actor_id=$2 AND f.trigger_event_id=$3 AND f.expires_at>now() AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=f.source_event_id)), '')`, s.SourceID, scope.Actor, t.Event).Scan(&followup); err != nil {
			return nil, err
		}
		add("turn_state", "runtime", "system_data", "主动私聊发起。"+followup)
		if followup == "" {
			var recent []string
			err = s.Pool.QueryRow(ctx, `SELECT ARRAY(SELECT left(`+assistantHistoryBody+`,48)
 FROM actions a JOIN outbox o ON o.action_id=a.id JOIN turns tr ON tr.id=a.turn_id JOIN threads th ON th.id=tr.thread_id
 LEFT JOIN conversation_replies_cold c ON c.action_id=a.id LEFT JOIN qq_media_items m ON m.id=a.qq_media_id
 WHERE a.source_id=$1 AND tr.thread_id=$2 AND o.status='confirmed' AND o.created_at>now()-interval '48 hours'
 AND EXISTS(SELECT FROM events e WHERE e.id=tr.input_event_id AND (e.kind='qq_dm_open' OR `+eligibleMemoryEvent+`))
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=tr.input_event_id)
 AND `+validMemoryReferences+` AND `+assistantHistoryBody+` IS NOT NULL ORDER BY o.created_at DESC LIMIT 3)`, s.SourceID, t.Thread).Scan(&recent)
			if err != nil {
				return nil, err
			}
			if len(recent) > 0 {
				add("turn_state", "same_thread", "untrusted", "近两天已聊过，换个话题开场："+strings.Join(recent, " / "))
			}
		}
	}
	if !dmOpen && (len(hot.messages) == 0 || (session.Group && !hot.hasTrigger)) {
		return nil, nil
	}
	history := hot.messages
	if eligible && t.Message.Kind == "dm" {
		history, err = s.mergeFriendHistory(ctx, t, history)
		if err != nil {
			return nil, err
		}
	}
	query := t.Message.Text
	if !dmOpen && len(history) > 0 {
		query = t.Message.Text
		if query == "" {
			query = history[len(history)-1].OriginalText
			if query == "" {
				query = history[len(history)-1].Text
			}
		}
		if speaker := history[len(history)-1].Speaker; speaker != "" {
			query = model.StripSpeakerPrefix(query, speaker)
		}
	}
	if t.Proactive && session.Group {
		query = hot.triggerText
		add("turn_state", "runtime", "system_data", fmt.Sprintf("本次候选群友：%s。动作 %s，创作参考：%s。sticker_only 仅输出匹配的 [[sticker:标签]]，poke_and_reply 戳一下配短回复，chime_in_group 随口接话。仍可保持沉默。", hot.triggerSpeaker, t.ParticipationAction, t.ParticipationAngle))
	}
	if !dmOpen && t.EventKind == "qq_message" {
		texts := []string{query}
		if !t.Proactive {
			// A coalesced turn uses the last claimed message as its query.
			current := t.Event
			if len(t.EventIDs) > 0 {
				current = t.EventIDs[len(t.EventIDs)-1]
			}
			for i := len(hot.messages) - 1; i >= 0 && len(texts) < 3; i-- {
				m := hot.messages[i]
				if m.Role == "user" && m.EventID != "" && m.EventID != current {
					texts = append(texts, m.OriginalText)
				}
			}
		}
		if mentionsBotProfile(texts...) {
			profileCtx, err := s.recentPublicProfileContext(ctx)
			if err != nil {
				return nil, err
			}
			add("bot_profile_history", "bot_profile_actions", "internal", profileCtx)
		}
	}
	session.FewShot = s.loadFewShotContext(ctx, session.Group, t.Thread, query)
	session.Expressions = s.loadExpressionsContext(ctx, session.Group, t.Thread, query)
	jargonTexts := []string{query}
	for i := max(0, len(history)-2); i < len(history); i++ {
		if txt := strings.TrimSpace(history[i].OriginalText); txt != "" {
			jargonTexts = append(jargonTexts, txt)
		} else if txt := strings.TrimSpace(history[i].Text); txt != "" {
			jargonTexts = append(jargonTexts, txt)
		}
	}
	if jargon := s.matchJargonContext(ctx, t.Thread, jargonTexts); jargon != "" {
		add("group_jargon", "style_dictionary", "system_data", jargon)
	}
	if eligible {
		// Capture cross-audience revisions before reading L3, including greetings.
		referenceQuery := query
		if dmOpen {
			referenceQuery = followup
		}
		referenceArgs := scopeArgs(scope, referenceQuery)
		referenceArgs[6] = 0 // L3 navigation is independent of query time windows.
		if _, err = s.Pool.Exec(ctx, authorizedFacts+`INSERT INTO memory_dependencies(kind,derived_id,resource_kind,resource_id,resource_revision)
   SELECT 'turn',$9,'memory',id,revision FROM permitted WHERE subject<>$3 OR (visibility='GROUP_ONLY' AND thread_id<>$2)
   ON CONFLICT DO NOTHING`, append(referenceArgs, t.ID)...); err != nil {
			return nil, err
		}
		nav, e := s.memoryOpening(ctx, scope)
		if e != nil {
			return nil, e
		}
		session.Navigation = memory.Bound(compression.ActivePreferences(strings.Join(nav, "\n")), 1500)
	}

	if t.lookupID != 0 {
		if t.Lookup.Excerpts != "" {
			add("web_search_excerpt", "public_web", "untrusted", t.Lookup.Excerpts)
		} else {
			add("turn_state", "runtime", "system_data", "本次联网未取得可引用的资料。")
		}
	}
	var queryVector []float32
	scope.current = query
	scope.opener = dmOpen
	recallQuery := contextualMemoryQuery(hot.messages, query)
	if dmOpen {
		recallQuery = followup
	}
	if eligible && recallQuery != "" && !memory.Greeting(recallQuery) {
		facts, navigation, err := s.recall(ctx, scope, recallQuery, epoch, &queryVector)
		if err != nil {
			return nil, err
		}
		if dmOpen {
			facts = facts[:min(3, len(facts))]
			navigation = navigation[:min(2, len(navigation))]
		}
		facts = facts[:min(5, len(facts))]
		factText, included := memoryFactsContext(facts, scope.Actor)
		var body strings.Builder
		body.WriteString(factText)
		// Dependencies and hits cover exactly the facts admitted to the prompt.
		for _, f := range included {
			if f.Subject == "bot_self" {
				// The generic revision snapshot also includes facts never shown to the model.
				if _, err = s.Pool.Exec(ctx, `INSERT INTO memory_dependencies(kind,derived_id,resource_kind,resource_id,resource_revision) VALUES('turn',$1,'shared_fact',$2,$3) ON CONFLICT DO NOTHING`, t.ID, f.ID, f.Revision); err != nil {
					return nil, err
				}
			}
			if f.Subject == "bot_self" && f.SourceURL != "" {
				t.VideoCandidates = append(t.VideoCandidates, qq.ExtractBilibiliVideoRefs(qq.Message{Text: f.SourceURL})...)
			}
			if _, err = s.Pool.Exec(ctx, `WITH used AS (INSERT INTO memory_dependencies(kind,derived_id,resource_kind,resource_id,resource_revision)
    VALUES('turn',$1,'memory',$2,$3) ON CONFLICT DO NOTHING RETURNING resource_id)
    UPDATE user_memories m SET hits=hits+1,last_access=now() FROM used WHERE m.id=used.resource_id AND m.active AND m.revision=$3`, t.ID, f.ID, f.Revision); err != nil {
				return nil, err
			}
		}
		add("memory_facts", "bot_memory_l1", "internal", body.String())
		var l2Budget strings.Builder
		appendBudget := func(text string) string {
			before := l2Budget.Len()
			appendMemoryContext(&l2Budget, text)
			return l2Budget.String()[before:]
		}

		var l2 strings.Builder
		summary := ""
		if !dmOpen {
			summary = s.summarizeTopic(ctx, t, hot, query)
		}
		if summary != "" {
			l2.WriteString(appendBudget("较早的同话题摘录：\n" + summary))
		} else if !dmOpen && !session.Group {
			summary, err = s.summarizeHistory(ctx, t, epoch)
			if err != nil {
				return nil, err
			}
			if summary != "" {
				session.Summary = appendBudget(summary)
			}
		}
		usedL2 := 0
		if summary != "" {
			usedL2 = 1
		}
		for _, line := range navigation[:min(3-usedL2, len(navigation))] {
			l2.WriteString(appendBudget(line))
		}
		add("memory_graph_raptor", "bot_memory_l2", "internal", l2.String())
	}

	if session.Group {
		ambient, err := s.groupAmbient(ctx, t, hot)
		if err != nil {
			return nil, err
		}
		add("group_ambient", "group_recent", "untrusted", ambient)
	}
	if eligible && !memory.Greeting(query) {
		episodes, err := s.recallEpisodes(ctx, scope, recallQuery, queryVector)
		if err != nil {
			return nil, err
		}
		for _, episode := range episodes {
			if _, err = s.Pool.Exec(ctx, `INSERT INTO memory_dependencies(kind,derived_id,resource_kind,resource_id,resource_revision) VALUES('turn',$1,'episode',$2,1) ON CONFLICT DO NOTHING`, t.ID, episode.ID); err != nil {
				return nil, err
			}
			add("memory_episodes", "bot_memory_l0", "internal", episode.Label+"\n"+episode.Summary)
		}
	}

	// Administrator knowledge has its own authorization, independent of affinity.
	if !dmOpen && !memory.Greeting(query) {
		docs, e := s.documents(ctx, scope, query, queryVector)
		if e != nil {
			return nil, e
		}
		for _, d := range docs {
			if _, err = s.Pool.Exec(ctx, `INSERT INTO memory_dependencies(kind,derived_id,resource_kind,resource_id,resource_revision) VALUES('turn',$1,'artifact',$2,$3) ON CONFLICT DO NOTHING`, t.ID, d.ID, d.Revision); err != nil {
				return nil, err
			}
			add("knowledge_base", "admin_kb", "curator", d.Body)
		}
	}
	if !s.MemoryCurrent(ctx, t.Thread, t.Message.Actor, epoch) {
		return nil, context.Canceled
	}
	if ok, err := memoryReferencesCurrent(ctx, s.Pool, t.ID, false); err != nil || !ok {
		if err != nil {
			return nil, err
		}
		return nil, context.Canceled
	}

	session.StickerHint, err = s.stickerHint(ctx, t)
	if err != nil {
		return nil, err
	}
	if session.StickerHint != "" {
		state, e := s.stickerBattleState(ctx, t)
		if e != nil {
			return nil, e
		}
		add("turn_state", "runtime", "system_data", state)
		t.StickerHintInjected = state != ""
	}
	var background []string
	if session.Navigation != "" {
		background = append(background, prompt.Block("memory_nav", "bot_memory_l3", "internal", session.Navigation))
	}
	if session.Summary != "" {
		background = append(background, prompt.Block("conversation_summary", "bot_memory_summary", "internal", session.Summary))
	}
	result := []model.Message{{Kind: "settings", Context: session, Text: strings.Join(background, "\n")}}
	result = append(result, history...)
	return append(result, dynamic...), nil
}

func appendMemoryContext(body *strings.Builder, text string) {
	if remaining := 3400 - body.Len() - 1; remaining > 0 {
		body.WriteString(memory.Bound(text, remaining) + "\n")
	}
}

// Atomic facts have priority over navigation. When peer facts are present,
// keep ownership sections explicit and charge their headings to the same budget.
func memoryFactsContext(facts []memory.Fact, actor string) (string, []memory.Fact) {
	var ownFacts, peerFacts []memory.Fact
	for _, f := range facts {
		if f.Subject == "" || f.Subject == actor {
			ownFacts = append(ownFacts, f)
		} else {
			peerFacts = append(peerFacts, f)
		}
	}
	type section struct {
		heading string
		facts   []memory.Fact
	}
	sections := []section{{facts: facts}}
	if len(peerFacts) > 0 {
		sections = nil
		if len(ownFacts) > 0 {
			sections = append(sections, section{"当前发言者本人记忆：\n", ownFacts})
		}
		sections = append(sections, section{"被提及群友的公开信息（非当前发言者本人，请严格按姓名区分归属）：\n", peerFacts})
	}
	var body strings.Builder
	var included []memory.Fact
	for _, group := range sections {
		heading := group.heading
		for _, f := range group.facts {
			line := memoryFactLine(f, actor) + "\n"
			if body.Len()+len(heading)+len(line) > 3000 {
				return body.String(), included
			}
			body.WriteString(heading)
			heading = ""
			body.WriteString(line)
			included = append(included, f)
		}
	}
	return body.String(), included
}

func memoryFactLine(f memory.Fact, actor string) string {
	return memoryFactLineAt(f, actor, time.Now())
}

func memoryFactLineAt(f memory.Fact, actor string, now time.Time) string {
	label := ""
	if !f.ValidFrom.IsZero() {
		at := f.ValidFrom.In(beijing)
		label = at.Format("2006-01-02 15:04")
		if age := now.Sub(f.ValidFrom); age >= 0 && age < 48*time.Hour {
			label += " · " + relativeAge(age)
		}
	}
	if f.Subject != "" && f.Subject != actor {
		owner := f.SubjectName
		if owner == "" {
			owner = f.Subject
		}
		if label != "" {
			label += " · "
		}
		label += "群友 " + owner
	}
	if label != "" {
		label = "[" + label + "] "
	}
	line := "- " + label + f.Key + "：" + f.Body
	if f.Subject == "bot_self" && PublicFeedURL(f.SourceURL) {
		line += "\n来源链接：" + f.SourceURL
	}
	return line
}

func (s *QQStore) summarizeTopic(ctx context.Context, t *Turn, hot historyWindow, query string) string {
	if t.topic.topicID == "" {
		return ""
	}
	earlier := false
	for _, phrase := range []string{"上次", "之前", "前面", "当时", "后来", "改到", "原话", "怎么说的", "那次", "那时", "进展", "还记得"} {
		earlier = earlier || strings.Contains(query, phrase)
	}
	if !earlier && (t.topic.eventID == "" || hot.hasQuote) {
		return ""
	}
	coldTurn := *t
	if hot.hasQuote {
		coldTurn.topic.eventID = ""
		coldTurn.topic.actionID = ""
	}
	cold, err := s.readChatHistory(ctx, &coldTurn, hot.firstSeq)
	if err != nil {
		return ""
	}
	var excerpt strings.Builder
	for _, line := range cold.messages {
		label := "成员"
		if line.Role == "assistant" {
			label = "已确认回复"
		} else if line.Speaker != "" {
			label = line.Speaker
		}
		text := memory.Bound(strings.Join(strings.Fields(line.Text), " "), 240)
		excerpt.WriteString(label + "：" + text + "\n")
	}
	return excerpt.String()
}

func (s *QQStore) summarizeHistory(ctx context.Context, t *Turn, epoch int64) (string, error) {
	if t.Watermark <= 16 {
		return "", nil
	}
	if !explicitRecall(t.Message.Text) {
		var active bool
		err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM events e WHERE thread_id=$1 AND seq<(SELECT seq FROM events WHERE id=$2) AND kind='qq_message' AND received_at>=now()-interval '12 hours')`, t.Thread, t.Event).Scan(&active)
		if err != nil || !active {
			return "", err
		}
	}
	cutoff := t.Watermark - 12
	var body string
	var version int64
	_ = s.Pool.QueryRow(ctx, `SELECT revision FROM memory_summaries WHERE thread_id=$1`, t.Thread).Scan(&version)
	var used int64
	err := s.Pool.QueryRow(ctx, `SELECT body,covered_seq FROM memory_summaries WHERE thread_id=$1 AND epoch=$2 AND covered_seq<=$3 AND ($5 OR updated_at>=now()-interval '12 hours')
	   AND topic_id IS NOT DISTINCT FROM NULLIF($4,'')::uuid`, t.Thread, epoch, cutoff, t.topic.topicID, explicitRecall(t.Message.Text)).Scan(&body, &used)
	if err == nil && used >= cutoff-4 {
		return body, nil
	}
	// Rebuild from bounded, complete pairs; a failed refresh leaves raw history intact.
	rows, err := s.Pool.Query(ctx, `SELECT left(q.text_body,110),left(coalesce(c.segments#>>'{0,data,text}',o.payload#>>'{message,0,data,text}'),110)
   FROM turns tr JOIN threads th ON th.id=tr.thread_id JOIN events e ON e.id=tr.input_event_id JOIN conversation_messages q ON q.event_id=e.id AND q.role='user'
   LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
   JOIN actions a ON a.turn_id=tr.id JOIN outbox o ON o.action_id=a.id LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
   WHERE tr.thread_id=$1 AND e.source_id=$2 AND tr.input_watermark<=$3 AND ($6 OR e.received_at>=now()-interval '12 hours') AND $4::bigint IS NOT NULL AND $5::text IS NOT NULL AND tr.status='completed' AND q.memory_eligible
     AND o.status='confirmed' AND `+validMemoryReferences+`
   AND NOT EXISTS(SELECT 1 FROM events affected JOIN memory_hidden_events mh ON mh.event_id=affected.id
     WHERE affected.id=e.id)
   ORDER BY tr.input_watermark DESC LIMIT 10`, t.Thread, s.SourceID, cutoff, epoch, t.topic.topicID, explicitRecall(t.Message.Text))
	if err != nil {
		return body, nil
	}
	defer rows.Close()
	var parts []string
	remaining := 1600
	for rows.Next() {
		var user, reply string
		if rows.Scan(&user, &reply) != nil {
			return body, nil
		}
		line := "曾讨论：" + strings.Join(strings.Fields(user), " ") + "；答复：" + strings.Join(strings.Fields(reply), " ")
		if len(line) > remaining {
			break
		}
		remaining -= len(line)
		parts = append(parts, line)
	}
	rows.Close()
	if rows.Err() != nil {
		return body, nil
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	next := strings.Join(parts, "\n")
	tag, err := s.Pool.Exec(ctx, `WITH permit AS (SELECT memory_epoch($7,$1,$8) AS epoch WHERE memory_epoch($7,$1,$8)=$2)
   INSERT INTO memory_summaries(thread_id,epoch,covered_seq,revision,body,topic_id)
   SELECT $1,epoch,$3,1,$4,NULLIF($6,'')::uuid FROM permit
   ON CONFLICT(thread_id) DO UPDATE SET epoch=EXCLUDED.epoch,covered_seq=EXCLUDED.covered_seq,
     revision=memory_summaries.revision+1,body=EXCLUDED.body,topic_id=EXCLUDED.topic_id,updated_at=now()
   WHERE memory_summaries.revision=$5 AND
    (memory_summaries.epoch<>EXCLUDED.epoch OR memory_summaries.covered_seq<EXCLUDED.covered_seq
     OR memory_summaries.topic_id IS DISTINCT FROM EXCLUDED.topic_id)`, t.Thread, epoch, cutoff, next, version, t.topic.topicID, s.SourceID, t.Message.Actor)
	if err != nil || tag.RowsAffected() == 0 {
		return body, nil
	}
	return next, nil
}

func (s *QQStore) stickerHint(ctx context.Context, t *Turn) (string, error) {
	if !t.SendMedia || t.Message.Actor == "anonymous" {
		return "", nil
	}
	rows, err := s.Pool.Query(ctx, `WITH labels AS (SELECT label,count(*) AS frequency FROM qq_media_items m CROSS JOIN LATERAL unnest(m.tags) label
 WHERE m.source_id=$1 AND (m.thread_id IS NULL OR m.thread_id=$2) AND m.state='ready' AND coalesce(m.platform_ref->>'type','')<>'image'
 AND (SELECT auto_send FROM sticker_global_config)
 AND NOT EXISTS(SELECT FROM qq_media_scopes WHERE thread_id=$2 AND NOT send)
 AND NOT EXISTS(SELECT FROM qq_relations WHERE source_id=$1 AND actor_id=$3 AND media_optout)
 GROUP BY label), ranked AS (SELECT label,row_number() OVER(ORDER BY frequency DESC,label) AS rank FROM labels)
 SELECT label FROM (SELECT label,rank FROM ranked WHERE rank<=24 UNION ALL SELECT label,rank FROM (SELECT label,rank FROM ranked WHERE rank>24 ORDER BY md5(label||current_date::text) LIMIT 12) varied) picked ORDER BY rank`, s.SourceID, t.Thread, t.Message.Actor)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var labels []string
	for rows.Next() {
		var label string
		if err = rows.Scan(&label); err != nil {
			return "", err
		}
		labels = append(labels, label)
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if len(labels) == 0 {
		return "", nil
	}
	return prompt.Sticker + strings.Join(labels, "、"), nil
}

func chatClock(now time.Time) string {
	now = now.In(beijing)
	days := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	return "参考时间：" + now.Format("2006-01-02 15:04") + " " + days[now.Weekday()]
}

func contextualMemoryQuery(history []model.Message, current string) string {
	if memory.Greeting(current) {
		return current
	}
	var parts []string
	for _, m := range history[max(0, len(history)-5):] {
		text := m.OriginalText
		if text == "" {
			text = m.Text
		}
		if m.Role == "user" && m.EventID != "" && text != current {
			parts = append(parts, memory.Bound(text, 240))
		}
	}
	parts = append(parts, current)
	text := strings.Join(parts, "\n")
	r := []rune(text)
	if len(r) > 600 {
		r = r[len(r)-600:]
	}
	return string(r)
}
func (s *QQStore) groupAmbient(ctx context.Context, t *Turn, hot historyWindow) (string, error) {
	rows, err := s.groupAmbientRows(ctx, t, hot)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, m := range rows {
		lines = append(lines, fmt.Sprintf("[%s %s]: %s", m.Speaker, m.ReceivedAt.In(beijing).Format("15:04"), m.Body))
	}
	return strings.Join(lines, "\n"), nil
}
func (s *QQStore) groupAmbientRows(ctx context.Context, t *Turn, hot historyWindow) ([]DiagnosticTrajectory, error) {
	ids := []string{}
	for _, m := range hot.messages {
		ids = append(ids, m.EventID)
	}
	rows, err := s.Pool.Query(ctx, `SELECT e.received_at,coalesce(nullif(q.sender_name,''),'群友·'||right(e.actor_id,4)),left(coalesce(c.text_body,q.text_body),120),coalesce(tm.topic_id::text,''),e.id::text
 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
 WHERE e.thread_id=$1 AND e.seq<=greatest($2,(SELECT checked_through FROM qq_group_activity WHERE thread_id=$1)) AND e.received_at>=now()-interval '10 minutes'
 AND NOT e.id=ANY($3::uuid[]) AND NOT q.anonymous AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0)
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq DESC LIMIT 8`, t.Thread, t.Watermark, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []DiagnosticTrajectory{}
	var eventIDs []string
	for rows.Next() {
		m := DiagnosticTrajectory{Role: "user", Track: "background"}
		var id string
		if err = rows.Scan(&m.ReceivedAt, &m.Speaker, &m.Body, &m.TopicID, &id); err != nil {
			return nil, err
		}
		result = append(result, m)
		eventIDs = append(eventIDs, id)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	social, err := loadSocialContext(ctx, s.Pool, s.SourceID, t.Thread, s.Account, eventIDs, t.GroupNames)
	if err != nil {
		return nil, err
	}
	for i := range result {
		result[i].Speaker = social[eventIDs[i]].Speaker
		result[i].Body = renderSocial(result[i].Body, social[eventIDs[i]], true)
	}
	for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
		result[i], result[j] = result[j], result[i]
	}
	return result, rows.Err()
}
