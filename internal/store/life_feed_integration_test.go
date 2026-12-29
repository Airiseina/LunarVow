//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"lunarvow/internal/model"
)

func TestLifeFeedRetryDelaysAndManualReset(t *testing.T) {
	s := profileAssetDB(t)
	repo := ExternalPlugins{Pool: s.Pool, SourceID: s.SourceID}
	ctx := t.Context()
	batch2Exec(t, s, `INSERT INTO bot_life_feeds(source_id,origin,idempotency_key,kind,title,raw_text)
		VALUES($1,'surf','first','article','一','一'),($1,'surf','second','article','二','二')`, s.SourceID)
	claim := func(attempt int) LifeFeed {
		t.Helper()
		f, ok, err := repo.ClaimLifeFeed(ctx)
		if err != nil || ok != (attempt > 0) || f.Attempts != attempt {
			t.Fatalf("claim attempt %d: id=%d got=%d ok=%v err=%v", attempt, f.ID, f.Attempts, ok, err)
		}
		return f
	}
	fail := func(f LifeFeed, cause error, delay time.Duration) {
		t.Helper()
		if err := repo.FinishLifeFeed(ctx, f, LifeFeedResult{}, cause); err != nil {
			t.Fatal(err)
		}
		row, err := repo.LifeFeed(ctx, f.ID)
		if err != nil || row.Attempts != f.Attempts {
			t.Fatal(row.Attempts, err)
		}
		if delay == 0 {
			if row.State != "failed" || row.LeaseUntil != nil {
				t.Fatal("third failure must exhaust budget")
			}
		} else if row.State != "pending" || row.LeaseUntil == nil || (time.Until(*row.LeaseUntil)-delay).Abs() > 5*time.Second {
			t.Fatal("wrong retry deadline", row.State, row.LeaseUntil, delay)
		}
	}
	limit := model.Failure{Code: "rate_limited", Retry: true}
	stale := claim(1)
	fail(stale, limit, 2*time.Minute)
	other := claim(1)
	if other.ID == stale.ID {
		t.Fatal("sibling reclaimed the delayed feed")
	}
	claim(0)
	if err := repo.LifeFeedAction(ctx, stale.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	first := claim(1)
	if first.ID != stale.ID {
		t.Fatal("manual retry did not reset delay")
	}
	if err := repo.FinishLifeFeed(ctx, stale, LifeFeedResult{InterestScore: 3}, nil); err != nil {
		t.Fatal(err)
	}
	fail(first, context.DeadlineExceeded, 2*time.Minute)
	claim(0)
	for i, delay := range []time.Duration{10 * time.Minute, 0} {
		batch2Exec(t, s, `UPDATE bot_life_feeds SET lease_until=now() WHERE id=$1`, first.ID)
		fail(claim(i+2), limit, delay)
		claim(0)
	}
}
