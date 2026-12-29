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

func (s *QQStore) participationReply(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, reply string) error {
	if err := assign(ctx, tx, event, m.Actor, "clarification", 0); err != nil {
		return err
	}
	return s.enqueue(ctx, tx, m, event, thread, "", reply, nil)
}

func (s *QQStore) adminParticipation(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread, text string) (bool, error) {
	words := parseAdminCommand(text)
	if len(words) < 2 {
		return false, nil
	}
	switch words[1] {
	case "help":
		return true, s.participationReply(ctx, tx, m, event, thread, adminHelp)
	case "stop":
		target := thread
		if len(words) == 4 && (words[2] == "dm" || words[2] == "group") && qq.ID(words[3]).Positive() {
			if err := tx.QueryRow(ctx, `SELECT id::text FROM threads WHERE logical_key=$1`, "qq:"+s.Account+":"+words[2]+":"+words[3]).Scan(&target); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return true, s.participationReply(ctx, tx, m, event, thread, "未找到该会话，无法执行停止操作。")
				}
				return true, err
			}
		} else if len(words) != 2 {
			return true, s.participationReply(ctx, tx, m, event, thread, "格式为 /管理 停止 [私聊|群 QQ号或群号]。")
		}
		if err := stopThread(ctx, tx, target); err != nil {
			return true, err
		}
		return true, s.participationReply(ctx, tx, m, event, thread, "已中止指定会话的在途回复。")
	case "status":
		return true, s.participationReply(ctx, tx, m, event, thread, "服务正常。管理面板可查看模型、记忆与任务状态。")
	case "trigger":
		target := ""
		if len(words) == 4 && (words[2] == "dm" || words[2] == "group_open") && qq.ID(words[3]).Positive() {
			target = words[3]
		}
		if len(words) < 3 || len(words) > 4 || !validTrigger(words[2]) || len(words) == 4 && target == "" {
			return true, s.participationReply(ctx, tx, m, event, thread, "格式为 /管理 触发 记忆|群巡检|群开场|主动私聊|评判|表情巡视 [主动私聊可选好友QQ，群开场可选群号]。")
		}
		if _, err := queueAdminTrigger(ctx, tx, s.SourceID, words[2], m.Actor, event, target); err != nil {
			return true, err
		}
		return true, s.participationReply(ctx, tx, m, event, thread, "已触发 "+adminTriggerName(words[2])+"，完成后回报结果。")
	case "group":
		if len(words) == 4 && qq.ID(words[2]).Positive() {
			if score, err := strconv.Atoi(words[3]); err == nil && score >= -100 && score <= 100 {
				r := Relations{Account: s.Account}
				if _, err = r.setGroupScore(ctx, tx, s.SourceID, words[2], score, thread, m.MessageID); err != nil {
					return true, err
				}
				return true, s.participationReply(ctx, tx, m, event, thread, fmt.Sprintf("当前群好感分 %d。", score))
			}
			if words[3] == "禁主动" || words[3] == "开主动" {
				if _, err := tx.Exec(ctx, `UPDATE qq_group_activity g SET proactive_optout=$2 FROM threads t WHERE t.id=g.thread_id AND t.logical_key=$1`, "qq:"+s.Account+":group:"+words[2], words[3] == "禁主动"); err != nil {
					return true, err
				}
				return true, s.participationReply(ctx, tx, m, event, thread, "已更新该群主动开场开关。")
			}
			if words[3] == "静默" || words[3] == "解除静默" {
				_, err := tx.Exec(ctx, `UPDATE qq_group_activity g SET muted_until=CASE WHEN $2 THEN 'infinity'::timestamptz ELSE NULL END,active_until=NULL,next_check_at=now() FROM threads t WHERE t.id=g.thread_id AND t.logical_key=$1`, "qq:"+s.Account+":group:"+words[2], words[3] == "静默")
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
			return true, s.participationReply(ctx, tx, m, event, thread, "格式为 /管理 群 群号 [分数|恢复|静默|解除静默|禁主动|开主动]。")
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
			return true, s.participationReply(ctx, tx, m, event, thread, "格式为 /管理 兴趣 添加 兴趣名、/管理 兴趣 删除 兴趣名 或 /管理 兴趣 列表。")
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
	    UPDATE qq_group_activity g SET checked_through=t.next_seq-1,next_check_at=now(),active_until=NULL
	    FROM threads t WHERE g.thread_id=$1 AND t.id=g.thread_id`, thread)
	return err
}

// Inspection follows both the next matured batch and the window boundary.
func (s *QQStore) NextGroupInspection(ctx context.Context, p qq.Policy) (time.Duration, error) {
	cfg, err := readRhythm(ctx, s.Pool)
	if err != nil {
		return 0, err
	}
	disabled := []string{}
	for id, off := range p.DisabledGroups {
		if off {
			disabled = append(disabled, id)
		}
	}
	var millis int
	err = s.Pool.QueryRow(ctx, `SELECT least(10000,greatest(250,coalesce(extract(epoch FROM(min(CASE WHEN g.active_until IS NOT NULL THEN least(g.active_until,coalesce((SELECT least(max(e.received_at)+$4*interval '1 second',min(e.received_at)+$5*interval '1 second') FROM qq_group_queue q JOIN events e ON e.id=q.event_id WHERE q.thread_id=t.id AND q.seq>g.checked_through),g.active_until)) ELSE g.next_check_at END)-clock_timestamp()))*1000,10000)))::int FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key='qq:'||$1||':group:'||t.group_id AND ($2='' OR t.group_id=$2) AND NOT(t.group_id=ANY($3::text[])) AND `+familiarGroup, s.Account, p.TrialGroup, disabled, cfg.DebounceSec, cfg.AdaptiveDebounceMaxSec).Scan(&millis)
	return time.Duration(millis) * time.Millisecond, err
}
func (s *QQStore) ScheduleParticipation(ctx context.Context, p qq.Policy, manual ...bool) error {
	cfg, err := readRhythm(ctx, s.Pool)
	if err != nil {
		return err
	}
	force := len(manual) > 0 && manual[0]
	rows, err := s.Pool.Query(ctx, `SELECT t.group_id FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key='qq:'||$1||':group:'||t.group_id AND ($2='' OR t.group_id=$2) AND `+familiarGroup+` AND EXISTS(SELECT FROM sources WHERE id=$4 AND enabled)
 AND ($3 OR g.active_until<=now() OR g.active_until IS NULL AND g.next_check_at<=now() OR EXISTS(SELECT FROM qq_group_queue x WHERE x.thread_id=t.id AND x.seq>g.checked_through) AND g.active_until>now()) ORDER BY g.next_check_at,t.id LIMIT 32`, s.Account, p.TrialGroup, force, s.SourceID)
	if err != nil {
		return err
	}
	groups, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	results := make(chan error, len(groups))
	count := 0
	for _, group := range groups {
		if p.CanSend("group", group) {
			count++
			go func() { results <- s.runGroupBatch(ctx, group, cfg, force) }()
		}
	}
	var first error
	for range count {
		if e := <-results; e != nil && first == nil {
			first = e
		}
	}
	return first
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
	var kind string
	if err := q.QueryRow(ctx, "SELECT kind FROM events WHERE id=$1", d.EventID).Scan(&kind); err != nil {
		return false, err
	}
	if kind == "qq_schedule_fire" {
		return s.scheduledActive(ctx, q, d, p)
	}
	if kind == "qq_group_open" {
		var ok bool
		err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM events e JOIN qq_group_activity g ON g.thread_id=e.thread_id WHERE e.id=$1 AND e.source_id=$2 AND e.proactive_until>clock_timestamp() AND g.score>=60 AND NOT g.proactive_optout AND coalesce(g.muted_until<=now(),true) AND (SELECT enabled FROM proactive_group_config))`, d.EventID, s.SourceID).Scan(&ok)
		return ok && p.CanSend("group", d.Group) && (p.TrialGroup == "" || p.TrialGroup == d.Group), err
	}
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
        AND g.active_until>clock_timestamp()
        )`, d.EventID, s.SourceID, d.ThreadID).Scan(&ok)
		return ok, err
	case "dm":
		return s.proactiveDMActive(ctx, q, d, p)
	default:
		return false, nil
	}
}
