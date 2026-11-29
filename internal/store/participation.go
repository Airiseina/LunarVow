package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
)

// A confirmed chat reply is one effective interaction. Friendship evidence is
// captured at ingress, so delayed receipts cannot credit a different membership.
func (s *QQStore) recordInteraction(ctx context.Context, tx pgx.Tx, action string) error {
	var m qq.Message
	var thread string
	var friend bool
	err := tx.QueryRow(ctx, `SELECT e.thread_id::text,e.actor_id,t.kind,COALESCE(t.group_id,''),q.platform_message_id,
	    t.kind='dm' OR q.sender_is_friend,e.received_at
	    FROM actions a JOIN events e ON e.id=a.event_id JOIN threads t ON t.id=e.thread_id
	    JOIN qq_messages q ON q.event_id=e.id
	    LEFT JOIN turns tr ON tr.id=a.turn_id LEFT JOIN tickets k ON k.id=a.ticket_id
	    WHERE a.id=$1 AND a.source_id=$2 AND NOT q.anonymous AND t.kind IN ('dm','group')
	    AND NOT EXISTS(SELECT 1 FROM affinity_ledger l WHERE l.source_id=e.source_id AND l.thread_id=e.thread_id
	      AND l.raw_message_id=q.platform_message_id AND l.change_reason IN ('mild','severe'))
	    AND (tr.status='completed' OR (k.workflow='chat.lookup.v1' AND k.state='succeeded' AND a.task_reply_kind='result'))`,
		action, s.SourceID).Scan(&thread, &m.Actor, &m.Kind, &m.Group, &m.MessageID, &friend, &m.OccurredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.applyAffinity(ctx, tx, m, thread, friend, redline.Clear)
	return err
}

const familiarGroup = `g.score>=60 AND (g.muted_until IS NULL OR g.muted_until<=now())`

func (s *QQStore) participationIntent(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, text string) (bool, error) {
	if m.Anonymous {
		return false, nil
	}
	if m.Kind == "group" && m.Mentioned && text == "请安静" {
		if _, err := tx.Exec(ctx, `INSERT INTO qq_group_activity(thread_id,muted_until) VALUES($1,now()+interval '1 hour')
          ON CONFLICT(thread_id) DO UPDATE SET muted_until=EXCLUDED.muted_until`, thread); err != nil {
			return true, err
		}
		return false, nil
	}
	mediaPreference := text == "关闭配图" || text == "开启配图"
	if m.Kind != "dm" || (text != "开启主动消息" && text != "关闭主动消息" && !mediaPreference) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, s.SourceID, m.Actor); err != nil {
		return true, err
	}
	if mediaPreference {
		optOut := text == "关闭配图"
		if _, err := tx.Exec(ctx, `UPDATE qq_relations SET media_optout=$3 WHERE source_id=$1 AND actor_id=$2`, s.SourceID, m.Actor, optOut); err != nil {
			return true, err
		}
		return false, nil
	}
	optOut := text == "关闭主动消息"
	if _, err := tx.Exec(ctx, `UPDATE qq_relations SET proactive_optout=$3 WHERE source_id=$1 AND actor_id=$2`, s.SourceID, m.Actor, optOut); err != nil {
		return true, err
	}
	return false, nil
}

func (s *QQStore) participationReply(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, reply string) error {
	if err := assign(ctx, tx, event, m.Actor, "clarification", 0); err != nil {
		return err
	}
	return s.enqueue(ctx, tx, m, event, thread, "", reply, nil)
}

func (s *QQStore) adminParticipation(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, text string) (bool, error) {
	words := strings.Fields(text)
	if text == "/help" {
		words = []string{"/bot", "help"}
	}
	if len(words) < 2 || words[0] != "/bot" {
		return false, nil
	}
	switch words[1] {
	case "help":
		return true, s.participationReply(ctx, tx, m, event, thread, "管理员命令：\n/bot status\n/bot relation <QQ号> [分数|刷屏|辱骂|恢复]\n/bot group <群号> [分数|恢复|静默|解除静默]\n/bot todo <add|list|done>\n/bot interest <add|list|remove>\n/bot trigger <memory|group|dm|rsi>\n引用消息后发送 收藏表情：标签")
	case "status":
		return true, s.participationReply(ctx, tx, m, event, thread, "服务正常。管理面板可查看模型、记忆与任务状态。")
	case "trigger":
		if len(words) != 3 || !validTrigger(words[2]) {
			return true, s.participationReply(ctx, tx, m, event, thread, "格式为 /bot trigger <memory|group|dm|rsi>。")
		}
		if _, err := queueAdminTrigger(ctx, tx, s.SourceID, words[2], m.Actor, event); err != nil {
			return true, err
		}
		return true, s.participationReply(ctx, tx, m, event, thread, "已触发 "+words[2]+"，完成后回报结果。")
	case "group":
		if len(words) == 4 && qq.ID(words[2]).Positive() {
			if score, err := strconv.Atoi(words[3]); err == nil && score >= -100 && score <= 100 {
				r := Relations{Account: s.Account}
				if _, err = r.setGroupScore(ctx, tx, s.SourceID, words[2], score, thread, m.MessageID); err != nil {
					return true, err
				}
				return true, s.participationReply(ctx, tx, m, event, thread, fmt.Sprintf("当前群好感分 %d。", score))
			}
			if words[3] == "静默" || words[3] == "解除静默" {
				_, err := tx.Exec(ctx, `UPDATE qq_group_activity g SET muted_until=CASE WHEN $2 THEN 'infinity'::timestamptz ELSE NULL END FROM threads t WHERE t.id=g.thread_id AND t.logical_key=$1`, "qq:"+s.Account+":group:"+words[2], words[3] == "静默")
				if err != nil {
					return true, err
				}
				return true, s.participationReply(ctx, tx, m, event, thread, "已更新群主动发言状态。")
			}
		}
		if len(words) == 4 && qq.ID(words[2]).Positive() && words[3] == "恢复" {
			tag, err := tx.Exec(ctx, `WITH banned AS (
			    SELECT g.thread_id,g.score FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id
			    WHERE t.logical_key=$1 AND g.score<0 FOR UPDATE OF g
			  ), restored AS (
			    INSERT INTO affinity_ledger(source_id,thread_id,raw_message_id,target_type,target_id,change_reason,delta)
			    SELECT $2,$3,$4,'group',$5,'admin_restore',5-score FROM banned ON CONFLICT DO NOTHING RETURNING delta
			  ) UPDATE qq_group_activity g SET score=g.score+r.delta,seed_pending=false,scored_at=now()
			    FROM restored r,banned b WHERE g.thread_id=b.thread_id`,
				"qq:"+s.Account+":group:"+words[2], s.SourceID, thread, m.MessageID, words[2])
			if err != nil {
				return true, err
			}
			reply := "该群当前无负分封禁。"
			if tag.RowsAffected() > 0 {
				reply = "已解封该群，当前好感度为 5 分。"
			}
			return true, s.participationReply(ctx, tx, m, event, thread, reply)
		}
		if len(words) != 3 || !qq.ID(words[2]).Positive() {
			return true, s.participationReply(ctx, tx, m, event, thread, "格式为 /bot group 群号，可在末尾加「恢复」解封。")
		}
		var score, retained, sampled, suppressed int
		var band string
		var muted, newGroup bool
		err := tx.QueryRow(ctx, `SELECT g.score,
          COALESCE(g.muted_until>now(),false),g.observed_count,g.sampled_count,g.suppressed_count,`+isNewGroup+`
          FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key=$1`,
			"qq:"+s.Account+":group:"+words[2]).Scan(&score, &muted, &retained, &sampled, &suppressed, &newGroup)
		if errors.Is(err, pgx.ErrNoRows) {
			return true, s.participationReply(ctx, tx, m, event, thread, "这个群还没有已确认的参与记录。")
		}
		if err != nil {
			return true, err
		}
		band = groupBand(score, newGroup)
		reply := fmt.Sprintf("群互动分 %d，状态 %s，主动静默 %t。已观察 %d 条，因配额跳过 %d 条，未入队批次 %d。", score, band, muted, retained, sampled, suppressed)
		return true, s.participationReply(ctx, tx, m, event, thread, reply)
	case "relation":
		return true, s.adminRelation(ctx, tx, m, event, thread, words)
	case "todo":
		return true, s.adminTodo(ctx, tx, m, event, thread, words)
	case "interest":
		if len(words) == 3 && words[2] == "list" {
			var labels string
			if err := tx.QueryRow(ctx, `SELECT coalesce(string_agg(label,'、' ORDER BY label),'暂无兴趣') FROM qq_interests WHERE source_id=$1 AND active`, s.SourceID).Scan(&labels); err != nil {
				return true, err
			}
			return true, s.participationReply(ctx, tx, m, event, thread, labels)
		}
		label := strings.Join(words[min(3, len(words)):], " ")
		if len(words) < 4 || (words[2] != "add" && words[2] != "remove") || len(label) > 120 ||
			strings.ContainsFunc(text, unicode.IsControl) {
			return true, s.participationReply(ctx, tx, m, event, thread, "格式为 /bot interest add 兴趣名 或 /bot interest remove 兴趣名。")
		}
		tag, err := tx.Exec(ctx, `INSERT INTO qq_interests(source_id,label,source_event_id,active)
          SELECT $1::uuid,$2,$3::uuid,$4 WHERE (SELECT count(*) FROM qq_interests WHERE source_id=$1 AND active)<24
          OR EXISTS(SELECT 1 FROM qq_interests WHERE source_id=$1 AND label=$2)
          ON CONFLICT(source_id,label) DO UPDATE SET source_event_id=EXCLUDED.source_event_id,active=EXCLUDED.active,
          revision=qq_interests.revision+1`, s.SourceID, label, event, words[2] == "add")
		if err != nil {
			return true, err
		}
		reply := "已更新我的公开兴趣。"
		if tag.RowsAffected() == 0 {
			reply = "兴趣列表已满，请先移除一项。"
		}
		return true, s.participationReply(ctx, tx, m, event, thread, reply)
	default:
		return false, nil
	}
}

func (s *QQStore) queueGroupMessage(ctx context.Context, tx pgx.Tx, thread, event string, seq int64) error {
	if _, err := tx.Exec(ctx, `INSERT INTO qq_group_queue(thread_id,seq,event_id) VALUES($1,$2,$3)`, thread, seq, event); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `WITH evicted AS (
	    DELETE FROM qq_group_queue WHERE thread_id=$1 AND seq<=(SELECT seq FROM qq_group_queue
	      WHERE thread_id=$1 ORDER BY seq DESC OFFSET 50 LIMIT 1) RETURNING event_id
	  ), cleared AS (
	    UPDATE qq_messages SET text_body='',segments='[]',reply_to_message_id=NULL FROM evicted WHERE qq_messages.event_id=evicted.event_id
	  ) UPDATE qq_group_activity SET observed_count=observed_count+1,
	    sampled_count=sampled_count+(SELECT count(*) FROM evicted) WHERE thread_id=$1`, thread)
	return err
}

// A later manual increase must not resurrect a message selected before the downgrade.
func clearGroupParticipation(ctx context.Context, tx pgx.Tx, thread string) error {
	_, err := tx.Exec(ctx, `WITH discarded AS (DELETE FROM qq_group_queue WHERE thread_id=$1),
	    expired AS (UPDATE events SET chat_pending=false,qq_selected_at=NULL WHERE thread_id=$1 AND qq_observed
	      AND (chat_pending OR qq_selected_at>=now()-interval '3 minutes'))
	    UPDATE qq_group_activity g SET checked_through=t.next_seq-1,next_check_at=now()
	    FROM threads t WHERE g.thread_id=$1 AND t.id=g.thread_id`, thread)
	return err
}

// Poll briefly for newly arrived groups, and wake earlier for a known deadline.
func (s *QQStore) NextGroupInspection(ctx context.Context, p qq.Policy) (time.Duration, error) {
	var millis int
	disabled := make([]string, 0, len(p.DisabledGroups))
	for id, off := range p.DisabledGroups {
		if off {
			disabled = append(disabled, id)
		}
	}
	err := s.Pool.QueryRow(ctx, `SELECT least(10000,greatest(250,coalesce(extract(epoch FROM (min(greatest(g.next_check_at,e.received_at+interval '3 seconds'))-clock_timestamp()))*1000,10000)))::int
		FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id JOIN qq_group_queue q ON q.thread_id=t.id AND q.seq>g.checked_through
		JOIN events e ON e.id=q.event_id WHERE e.source_id=$1 AND ($2='' OR t.group_id=$2) AND NOT(t.group_id=ANY($3::text[])) AND `+familiarGroup, s.SourceID, p.TrialGroup, disabled).Scan(&millis)
	return time.Duration(millis) * time.Millisecond, err
}

func (s *QQStore) ScheduleParticipation(ctx context.Context, p qq.Policy) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var locked bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,602)) AND EXISTS(
      SELECT 1 FROM sources WHERE id=$1::uuid AND enabled)`, s.SourceID).Scan(&locked); err != nil || !locked {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT t.group_id FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id
	    WHERE t.logical_key='qq:'||$1||':group:'||t.group_id AND ($2='' OR t.group_id=$2)
	    AND `+familiarGroup+` AND g.next_check_at<=now() AND EXISTS(
	      SELECT 1 FROM qq_group_queue q WHERE q.thread_id=t.id AND q.seq>g.checked_through)
	    ORDER BY g.next_check_at,t.id LIMIT 32`, s.Account, p.TrialGroup)
	if err != nil {
		return err
	}
	groups, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, group := range groups {
		if !p.CanSend("group", group) {
			continue
		}
		if err = s.scheduleGroup(ctx, tx, group); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Apply the same test when choosing a question and when revalidating its reply.
// A direct answer can cite the question. Unquoted answers need a signal beyond
// merely sharing the Topic, since unrelated remarks and reactions are common.
const groupQuestionAnswered = `EXISTS(
  SELECT 1 FROM events newer JOIN qq_messages body ON body.event_id=newer.id
  JOIN qq_topic_members n ON n.event_id=newer.id
  WHERE newer.source_id=e.source_id AND newer.thread_id=e.thread_id AND newer.seq>e.seq
  AND newer.actor_id<>e.actor_id AND btrim(body.text_body)<>''
  AND body.text_body !~ ('` + groupQuestionPattern + `') AND body.text_body !~ '^(同问|蹲|我也想知道|我也不知道|[哈呵嗯哦]+)[！!。[:space:]]*$'
  AND (n.quoted_event_id=e.id OR (n.quoted_event_id IS NULL AND n.topic_id=m.topic_id
    AND body.text_body ~ '` + groupAnswerPattern + `')))`

const groupAnswerPattern = `(入口|地址|地点|位置|时间|价格|答案|原因|方法|报名|开放|营业|截止)(是|为|在|到)|` +
	`(^|[，,。[:space:]])(可以|不可以|不能|需要|不用|不需要|推荐|建议|试试|因为|记得是|就在|找到[了啦])|` +
	`[[:digit:]零一二两三四五六七八九十]+(点|时|元|块|号线)|https?://`

const groupQuestionPattern = `[？?]+[！!。…~～[:space:]]*$|(吗|么)[！!。…~～[:space:]]*$|` +
	`(^|[，,。[:space:]])(请问|有人知道|有人了解|求推荐|怎么|如何|为什么|能不能|谁能)|` +
	`(有什么|有哪些|有没有|在哪里|在哪儿|去哪儿|去哪里|怎么走|怎么用|怎么做|要不要|哪一[个家款])|` +
	`(在哪|几点|多少钱)[。…~～[:space:]]*$`

func (s *QQStore) scheduleGroup(ctx context.Context, tx pgx.Tx, group string) error {
	var thread string
	var from, through int64
	err := tx.QueryRow(ctx, `SELECT t.id::text,g.checked_through,GREATEST(g.checked_through,COALESCE((
        SELECT min(e.seq)-1 FROM events e WHERE e.thread_id=t.id AND e.seq>g.checked_through
        AND e.received_at>now()-interval '3 seconds'),t.next_seq-1))
      FROM threads t JOIN qq_group_activity g ON g.thread_id=t.id
      WHERE t.logical_key=$1 AND g.next_check_at<=now() AND `+familiarGroup+`
      FOR UPDATE OF t`, "qq:"+s.Account+":group:"+group).Scan(&thread, &from, &through)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var busy bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE source_id=$1 AND chat_pending
      AND NOT qq_observed AND received_at<now()-interval '15 seconds')
      OR (SELECT count(*) FROM turns tr JOIN events e ON e.id=tr.input_event_id
      WHERE e.source_id=$1 AND tr.status='running')>=2`, s.SourceID).Scan(&busy); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE qq_group_activity SET
      checked_through=CASE WHEN $3 THEN checked_through ELSE $2 END,
      next_check_at=now()+CASE WHEN $3 THEN interval '30 seconds' WHEN score>=80 THEN interval '5 minutes'
        WHEN score>=70 THEN interval '10 minutes' ELSE interval '15 minutes' END
      WHERE thread_id=$1 AND ($3 OR $2>checked_through)`, thread, through, busy); err != nil || busy || through == from {
		return err
	}
	// Local screening leaves the final decision on whether to speak to the model.
	tag, err := tx.Exec(ctx, `UPDATE events SET chat_pending=true,qq_selected_at=now() WHERE id=(
      SELECT e.id FROM events e JOIN qq_messages q ON q.event_id=e.id
      JOIN qq_group_queue queue ON queue.event_id=e.id
      LEFT JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
      LEFT JOIN qq_topic_members m ON m.event_id=e.id
      WHERE e.source_id=$1 AND e.thread_id=$2 AND e.qq_observed AND e.seq>$3 AND e.seq<=$4
      AND e.received_at BETWEEN now()-interval '30 minutes' AND now()-interval '3 seconds'
      AND COALESCE(r.score,5)>=0 AND octet_length(q.text_body)<=1200
      AND (q.segments @> '[{"type":"image"}]' OR
        (length(btrim(q.text_body))>=3 AND q.text_body !~ '^(哈+|呵+|嗯+|哦+|[[:punct:][:space:]0-9]+)$'))
      AND (q.text_body ~ $5 OR NOT EXISTS(SELECT FROM qq_messages asked WHERE asked.event_id=m.quoted_event_id AND asked.text_body ~ $5))
      AND NOT EXISTS(SELECT 1 FROM qq_group_queue dup JOIN qq_messages prior ON prior.event_id=dup.event_id
        WHERE dup.thread_id=e.thread_id AND dup.seq<e.seq AND
          ((q.text_body<>'' AND prior.text_body=q.text_body) OR (q.text_body='' AND prior.segments=q.segments)))
      AND q.text_body !~ '(^[[:space:]]*[/／]|身份证)'
      AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=e.id)
      AND (q.text_body !~ $5 OR NOT `+groupQuestionAnswered+`)
      AND NOT EXISTS(SELECT 1 FROM events pending WHERE pending.thread_id=e.thread_id AND pending.chat_pending)
      AND NOT EXISTS(SELECT 1 FROM turns tr WHERE tr.thread_id=e.thread_id AND tr.status='running')
      AND NOT EXISTS(SELECT 1 FROM actions a JOIN outbox o ON o.action_id=a.id
        LEFT JOIN qq_topic_members used ON used.event_id=a.event_id
        WHERE a.thread_id=e.thread_id AND a.qq_proactive='group'
        AND o.status IN ('pending','sending','confirmed','unknown','needs_attention')
        AND ((used.topic_id=m.topic_id AND a.created_at>now()-interval '30 minutes') OR a.created_at>now()-interval '5 minutes'))
      AND (SELECT count(*) FROM actions a JOIN outbox o ON o.action_id=a.id
        WHERE a.thread_id=e.thread_id AND a.qq_proactive='group' AND a.created_at>now()-interval '1 hour'
        AND o.status IN ('pending','sending','confirmed','unknown','needs_attention'))<3
      ORDER BY (q.sender_is_friend AND COALESCE(r.score,5)>=60) DESC,(q.text_body ~ $5) DESC,e.seq DESC LIMIT 1)`, s.SourceID, thread, from, through, groupQuestionPattern)
	if err == nil && tag.RowsAffected() == 0 {
		_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET suppressed_count=suppressed_count+1 WHERE thread_id=$1`, thread)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM qq_group_queue WHERE thread_id=$1 AND seq<=$2`, thread, through)
	}
	return err
}

func (s *QQStore) TurnParticipationActive(ctx context.Context, t *Turn, p qq.Policy) (bool, error) {
	return s.proactiveActive(ctx, s.Pool, &QQDelivery{Proactive: t.Message.Kind, Owner: t.Message.Actor, EventID: t.Event, ThreadID: t.Thread, Group: t.Message.Group}, p)
}

func (s *QQStore) DeliveryParticipationActive(ctx context.Context, d *QQDelivery, p qq.Policy) (bool, error) {
	if d.Proactive == "" {
		return true, nil
	}
	return s.proactiveActive(ctx, s.Pool, d, p)
}

func (s *QQStore) proactiveActive(ctx context.Context, q taskQuery, d *QQDelivery, p qq.Policy) (bool, error) {
	var ok bool
	switch d.Proactive {
	case "group":
		if (p.TrialGroup != "" && p.TrialGroup != d.Group) || !p.CanSend("group", d.Group) {
			return false, nil
		}
		err := q.QueryRow(ctx, `SELECT EXISTS(
        SELECT 1 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_topic_members m ON m.event_id=e.id JOIN qq_group_activity g ON g.thread_id=e.thread_id
        WHERE e.id=$1 AND e.source_id=$2 AND e.thread_id=$3 AND e.qq_observed AND e.qq_selected_at IS NOT NULL AND `+familiarGroup+`
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=e.id)
        AND (q.text_body !~ $4 OR NOT `+groupQuestionAnswered+`)
        )`, d.EventID, s.SourceID, d.ThreadID, groupQuestionPattern).Scan(&ok)
		return ok, err
	case "dm":
		return s.proactiveDMActive(ctx, q, d, p)
	default:
		return false, nil
	}
}
