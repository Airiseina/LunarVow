//go:build integration

package store

import (
	"testing"

	"lunarvow/internal/memory"
)

func TestMemoryVisibilityRequiresCurrentSemanticTarget(t *testing.T) {
	s := profileAssetDB(t)
	thread := batchThread(t, s, "dm")
	ctx := t.Context()
	batch2Exec(t, s, `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'20001',85)`, s.SourceID)
	observeDM(t, s, thread, 1, "记住：偏好=玩星露谷")
	shared := func(want int) {
		t.Helper()
		if got := batch2Count(t, s, `SELECT count(*) FROM user_memories WHERE active AND visibility_level='chat_shareable'`); got != want {
			t.Fatalf("%d shareable memories, want %d", got, want)
		}
	}
	shared(1)
	s.Memory.ClassifyConversations = true
	observeDM(t, s, thread, 2, "不可以在群里提我的偏好")
	shared(0)
	if batch2Count(t, s, `SELECT count(*) FROM memory_suppressions WHERE restriction='private'`) != 1 {
		t.Fatal("refusal did not immediately revoke sharing")
	}
	for seq := 3; seq <= 6; seq++ {
		x := claimDM(t, s, observeDM(t, s, thread, seq, "可以在群里提我的偏好"))
		shared(0)
		if len(x.Input.Facts) != 1 {
			t.Fatal("missing candidate")
		}
		x.Decision = memory.Decision{Action: "set_visibility", MemoryID: x.Input.Facts[0].ID, Key: "偏好", Visibility: "chat_shareable"}
		switch seq {
		case 3:
			x.Decision.MemoryID = 0
		case 4:
			x.Decision.MemoryID++
		case 5:
			batch2Exec(t, s, `UPDATE user_memories SET revision=revision+1 WHERE active`)
		}
		if err := s.CompleteExtraction(ctx, x, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	shared(1)
	observeDM(t, s, thread, 7, "忘记：偏好")
	if batch2Count(t, s, `SELECT count(*) FROM user_memories WHERE active`) != 0 {
		t.Fatal("deferred explicit forget")
	}
}
