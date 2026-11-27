package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

// Called only after the OneBot actor and administrator's friend DM are verified.
func (s *QQStore) adminTodo(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string, words []string) error {
	reply := func(text string) error { return s.participationReply(ctx, tx, m, event, thread, text) }
	const usage = "使用 /bot todo add 内容、/bot todo list 或 /bot todo done 编号。"
	if len(words) < 3 {
		return reply(usage)
	}
	switch words[2] {
	case "add":
		body := strings.Join(words[3:], " ")
		if body == "" || len(body) > 480 {
			return reply("请在 add 后填写待办内容，最多 480 字节。")
		}
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO qq_admin_todos(source_id,actor_id,event_id,body)
          SELECT $1,$2,$3,$4 WHERE (SELECT count(*) FROM qq_admin_todos
          WHERE source_id=$1 AND actor_id=$2 AND done_at IS NULL)<40 RETURNING id`, s.SourceID, m.Actor, event, body).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return reply("待办已满，请先完成一项。")
		}
		if err != nil {
			return err
		}
		return reply(fmt.Sprintf("已添加待办 #%d。", id))
	case "list":
		if len(words) != 3 {
			return reply(usage)
		}
		var body string
		err := tx.QueryRow(ctx, `SELECT COALESCE(string_agg('#'||id||' '||left(body,80),E'\n' ORDER BY id),'') FROM (
          SELECT id,body FROM qq_admin_todos WHERE source_id=$1 AND actor_id=$2 AND done_at IS NULL ORDER BY id LIMIT 8
        ) pending`, s.SourceID, m.Actor).Scan(&body)
		if err != nil {
			return err
		}
		if body == "" {
			return reply("当前没有未完成待办。")
		}
		return reply("未完成待办（最多 8 条）\n" + body)
	case "done":
		if len(words) != 4 {
			return reply(usage)
		}
		id, err := strconv.ParseInt(words[3], 10, 64)
		if err != nil || id <= 0 {
			return reply("请填写正确的待办编号。")
		}
		tag, err := tx.Exec(ctx, `UPDATE qq_admin_todos SET done_at=now()
          WHERE id=$1 AND source_id=$2 AND actor_id=$3 AND done_at IS NULL`, id, s.SourceID, m.Actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return reply("没有找到该编号的未完成待办。")
		}
		return reply(fmt.Sprintf("已完成待办 #%d。", id))
	default:
		return reply(usage)
	}
}
