package retriever

import (
	"lunarvow/internal/memory"
	"testing"
)

func TestKeywordZeroHitCannotBeRescuedByStaticWeight(t *testing.T) {
	docs := []memory.Fact{{ID: 1, Key: "称呼", Body: "小张", Weight: 1000}, {ID: 2, Key: "游戏", Body: "原神剧情"}}
	ids := Keywords("数据库迁移", docs, 8)
	if len(ids) != 0 {
		t.Fatal(ids)
	}
	ids = Keywords("原神", docs, 8)
	if len(ids) != 1 || ids[0] != 2 {
		t.Fatal(ids)
	}
}
