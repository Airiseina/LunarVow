package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrRelationInput  = errors.New("invalid QQ relation or score")
	ErrRelationSource = errors.New("QQ source is not available")
)

type Relations struct {
	Pool      *pgxpool.Pool
	Account   string
	QQAdminID string
}

type FriendScore struct {
	ProactiveSuspended bool       `json:"proactive_suspended"`
	UnansweredCount    int        `json:"unanswered_proactive_count"`
	NextProactiveAfter *time.Time `json:"next_proactive_after"`
	LastGroupActive    *time.Time `json:"last_group_active_at"`
	MediaOptout        bool       `json:"media_optout"`
	ProactiveOptout    bool       `json:"proactive_optout"`
	ID                 string
	Score              int
}

type GroupScore struct {
	WeatherCity     string     `json:"weather_city"`
	ProactiveOptout bool       `json:"proactive_optout"`
	NextOpenAfter   *time.Time `json:"next_open_after"`
	ActiveUntil     *time.Time `json:"active_until"`
	NextCheckAt     *time.Time `json:"next_check_at"`
	MutedUntil      string     `json:"muted_until"`
	ID              string
	Score           int
	Band            string
	Muted           bool
}

const isNewGroup = `t.created_at>now()-interval '7 days'`

func groupBand(score int, newGroup bool) string {
	switch {
	case score >= 80:
		return "active"
	case score >= 60:
		return "familiar"
	case newGroup:
		return "new"
	default:
		return "unfamiliar"
	}
}

func (r Relations) Available(ctx context.Context) (bool, error) {
	if r.Account == "" {
		return false, nil
	}
	var active bool
	err := r.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled)`,
		r.Account).Scan(&active)
	return active, err
}

func (r Relations) Friends(ctx context.Context, selected string) ([]FriendScore, error) {
	rows, err := r.Pool.Query(ctx, `SELECT r.proactive_suspended,r.unanswered_proactive_count,r.next_proactive_after,r.last_group_active_at,r.media_optout,r.proactive_optout,r.actor_id,r.score FROM qq_relations r JOIN sources s ON s.id=r.source_id
      WHERE s.kind='qq_onebot11' AND s.account_id=$1 AND r.actor_id<>$1
      ORDER BY (r.actor_id=$2) DESC,r.last_interaction_at DESC NULLS LAST,r.actor_id LIMIT 50`,
		r.Account, selected)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[FriendScore])
}

func (r Relations) Groups(ctx context.Context, selected string) ([]GroupScore, error) {
	rows, err := r.Pool.Query(ctx, `SELECT t.group_id,COALESCE(g.score,5),
      COALESCE(g.muted_until>now(),false),`+isNewGroup+`,g.active_until,g.next_check_at,coalesce(g.muted_until::text,''),coalesce(g.proactive_optout,false),g.next_open_after,coalesce(g.weather_city,'')
      FROM threads t LEFT JOIN qq_group_activity g ON g.thread_id=t.id
      WHERE t.kind='group' AND t.logical_key='qq:'||$1||':group:'||t.group_id
      ORDER BY (t.group_id=$2) DESC,COALESCE(g.scored_at,t.created_at) DESC,t.id LIMIT 50`, r.Account, selected)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (GroupScore, error) {
		var group GroupScore
		var newGroup bool
		err := row.Scan(&group.ID, &group.Score, &group.Muted, &newGroup, &group.ActiveUntil, &group.NextCheckAt, &group.MutedUntil, &group.ProactiveOptout, &group.NextOpenAfter, &group.WeatherCity)
		group.Band = groupBand(group.Score, newGroup)
		return group, err
	})
}

func (r Relations) SetScore(ctx context.Context, kind, id string, score int, username string) error {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != id || score > 100 || score < -100 ||
		(kind != "friend" && kind != "group") ||
		(kind == "friend" && id == r.Account) {
		return ErrRelationInput
	}

	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var source string
	err = tx.QueryRow(ctx, `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled FOR SHARE`,
		r.Account).Scan(&source)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRelationSource
	}
	if err != nil {
		return err
	}

	var previous int
	if kind == "friend" {
		previous, err = setFriendScore(ctx, tx, source, id, score)
	} else {
		previous, err = r.setGroupScore(ctx, tx, source, id, score)
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason)
      VALUES($1,'set_score',$2,$3,$4)`, "admin:"+username, "qq_"+kind+"_score", source+":"+id, fmt.Sprintf("%d -> %d", previous, score))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func setFriendScore(ctx context.Context, tx pgx.Tx, source, actor string, score int, origin ...string) (int, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, source, actor); err != nil {
		return 0, err
	}
	var previous int
	if err := tx.QueryRow(ctx, `SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2 FOR UPDATE`,
		source, actor).Scan(&previous); err != nil {
		return 0, err
	}
	if score == previous {
		return previous, nil
	}
	if added, err := logAffinity(ctx, tx, source, originValue(origin, 0), originValue(origin, 1), "friend", actor, "admin_set", score-previous, nil); err != nil || !added {
		return previous, err
	}
	_, err := tx.Exec(ctx, `UPDATE qq_relations SET score=$3 WHERE source_id=$1 AND actor_id=$2`, source, actor, score)
	return previous, err
}

func (r Relations) setGroupScore(ctx context.Context, tx pgx.Tx, source, id string, score int, origin ...string) (int, error) {
	var thread string
	err := tx.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,group_id) VALUES($1,'group',$2)
      ON CONFLICT(logical_key) DO UPDATE SET logical_key=EXCLUDED.logical_key RETURNING id::text`,
		"qq:"+r.Account+":group:"+id, id).Scan(&thread)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO qq_group_activity(thread_id) VALUES($1) ON CONFLICT DO NOTHING`, thread); err != nil {
		return 0, err
	}
	var previous int
	var newGroup bool
	if err = tx.QueryRow(ctx, `SELECT g.score,`+isNewGroup+`
      FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE g.thread_id=$1 FOR UPDATE OF g`,
		thread).Scan(&previous, &newGroup); err != nil {
		return 0, err
	}
	if previous != score {
		if added, err := logAffinity(ctx, tx, source, originValue(origin, 0), originValue(origin, 1), "group", id, "admin_set", score-previous, nil); err != nil || !added {
			return previous, err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET score=$2,band=$3,scored_at=now(),seed_pending=false WHERE thread_id=$1`, thread, score, groupBand(score, newGroup))
	if err == nil && previous >= 60 && score < 60 {
		err = clearGroupParticipation(ctx, tx, thread)
	}
	return previous, err
}

func originValue(origin []string, n int) string {
	if n < len(origin) {
		return origin[n]
	}
	return ""
}
