package store

import (
	"context"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

var openingURL = regexp.MustCompile(`(?i)https?://\S+`)

func openingLines(text string) []string {
	lines := strings.Split(openingURL.ReplaceAllString(text, ""), "\n")
	for i, line := range lines {
		lines[i] = strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, line)
	}
	return lines
}

func openingTerms(text string, singles bool) map[[2]rune]bool {
	terms := make(map[[2]rune]bool)
	var prev rune
	for _, r := range text {
		if prev != 0 {
			terms[[2]rune{prev, r}] = true
		}
		if singles {
			terms[[2]rune{0, r}] = true
		}
		prev = r
	}
	return terms
}

func openingOverlap(a, b string, singles, sameThread bool) bool {
	x, y := openingTerms(a, singles), openingTerms(b, singles)
	shared, pairs := 0, 0
	for k := range x {
		if y[k] {
			shared++
			if k[0] != 0 {
				pairs++
			}
		}
	}
	if singles && pairs < 4 {
		return false
	}
	dice := 2 * float64(shared) / float64(len(x)+len(y))
	contain := float64(shared) / float64(min(len(x), len(y)))
	if sameThread {
		return dice >= .48 || contain >= .62
	}
	return dice >= .62 || contain >= .78
}

func proactiveTextSimilar(candidate, prior string, sameThread bool) bool {
	left, right := openingLines(candidate), openingLines(prior)
	a, b := strings.Join(left, ""), strings.Join(right, "")
	if a == b {
		return a != ""
	}
	if min(utf8.RuneCountInString(a), utf8.RuneCountInString(b)) < 6 {
		return false
	}
	if openingOverlap(a, b, false, sameThread) {
		return true
	}
	for _, line := range left {
		if utf8.RuneCountInString(line) >= 8 && strings.Contains(b, line) {
			return true
		}
	}
	for _, line := range right {
		if utf8.RuneCountInString(line) >= 8 && strings.Contains(a, line) {
			return true
		}
	}
	// Reordered phrases in one bubble can survive even when a second bubble changes completely.
	if sameThread {
		for _, l := range left {
			for _, r := range right {
				if min(utf8.RuneCountInString(l), utf8.RuneCountInString(r)) >= 8 && openingOverlap(l, r, true, true) {
					return true
				}
			}
		}
	}
	return false
}

const dedupOpeningEvent = `(e.kind='qq_group_open' OR
 (e.kind='qq_dm_open' AND NOT EXISTS(SELECT FROM proactive_followups f WHERE f.trigger_event_id=e.id)) OR
 (e.kind='qq_schedule_fire' AND EXISTS(SELECT FROM bot_schedules b WHERE b.fired_event_id=e.id AND b.kind IN ('external_event','self_timer'))))`

func (s *QQStore) isRecentProactiveDuplicate(ctx context.Context, tx pgx.Tx, eventID, threadID, text string) (bool, error) {
	var applies, exact bool
	err := tx.QueryRow(ctx, `SELECT `+dedupOpeningEvent+`, EXISTS(SELECT FROM bot_recent_openings r
 WHERE r.source_id=e.source_id AND r.mentioned_at>now()-interval '48 hours'
 AND r.dedup_key='topic:'||md5(lower(regexp_replace($3,'[[:space:][:punct:]]','','g'))))
 FROM events e WHERE e.source_id=$1 AND e.id=$2`, s.SourceID, eventID, text).Scan(&applies, &exact)
	if err != nil || !applies || exact {
		return applies && exact, err
	}
	// Private texts are compared locally only. Never return them to prompt construction.
	rows, err := tx.Query(ctx, `SELECT a.thread_id::text,coalesce(`+assistantHistoryBody+`,'')
 FROM actions a JOIN events e ON e.id=a.event_id JOIN outbox o ON o.action_id=a.id
 LEFT JOIN conversation_replies_cold c ON c.action_id=a.id LEFT JOIN qq_media_items m ON m.id=a.qq_media_id
 WHERE a.source_id=$1 AND a.event_id<>$2 AND o.status IN ('confirmed','pending','sending')
 AND o.created_at>now()-interval '48 hours' AND `+dedupOpeningEvent+`
 ORDER BY o.created_at DESC LIMIT 40`, s.SourceID, eventID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var thread, prior string
		if err = rows.Scan(&thread, &prior); err != nil {
			return false, err
		}
		if proactiveTextSimilar(text, prior, thread == threadID) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *QQStore) openingHistory(ctx context.Context, thread string, dmOpen bool) (string, error) {
	var local, public []string
	err := s.Pool.QueryRow(ctx, `WITH recent AS (
 SELECT a.thread_id,o.created_at,`+assistantHistoryBody+` AS body
 FROM actions a JOIN outbox o ON o.action_id=a.id JOIN turns tr ON tr.id=a.turn_id
 JOIN threads th ON th.id=tr.thread_id AND th.id=a.thread_id JOIN events e ON e.id=tr.input_event_id
 LEFT JOIN bot_schedules b ON b.fired_event_id=e.id
 LEFT JOIN conversation_replies_cold c ON c.action_id=a.id LEFT JOIN qq_media_items m ON m.id=a.qq_media_id
 WHERE a.source_id=$1 AND o.status='confirmed' AND o.created_at>now()-interval '48 hours'
 AND ((th.id=$2 AND (e.kind IN ('qq_dm_open','qq_group_open','qq_schedule_fire') OR ($3 AND `+eligibleMemoryEvent+`)))
 OR (th.id<>$2 AND th.kind='group' AND e.kind IN ('qq_group_open','qq_schedule_fire') AND b.kind IS DISTINCT FROM 'reminder'))
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) AND `+validMemoryReferences+`
 ) SELECT ARRAY(SELECT left(body,100) FROM recent WHERE thread_id=$2 AND body IS NOT NULL ORDER BY created_at DESC LIMIT CASE WHEN $3 THEN 8 ELSE 6 END),
 ARRAY(SELECT left(body,80) FROM recent WHERE thread_id<>$2 AND body IS NOT NULL ORDER BY created_at DESC LIMIT 5)`, s.SourceID, thread, dmOpen).Scan(&local, &public)
	if err != nil {
		return "", err
	}
	var notes []string
	if len(local) > 0 {
		notes = append(notes, "近两天你在这里已经说过这些内容，绝对不要重复相同或相近的话题或措辞；没有真正的新话题就直接输出「保持沉默」："+strings.Join(local, " / "))
	}
	if len(public) > 0 {
		notes = append(notes, "近两天你在其他群已公开说过这些内容，避免重复话题和措辞，没有新话题就保持沉默："+strings.Join(public, " / "))
	}
	return strings.Join(notes, "\n"), nil
}
