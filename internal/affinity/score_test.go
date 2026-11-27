package affinity

import (
	"testing"

	"lunarvow/internal/redline"
)

func TestInitialGroupUsesFamiliarShare(t *testing.T) {
	for _, group := range []struct{ familiar, members, want int }{
		{0, 0, 5}, {0, 200, 5}, {2, 4, 32}, {4, 4, 60}, {5, 4, 60},
	} {
		if got := InitialGroup(group.familiar, group.members); got != group.want {
			t.Errorf("%d familiar among %d members gave %d, want %d", group.familiar, group.members, got, group.want)
		}
	}
}

func TestScoreThresholds(t *testing.T) {
	for _, c := range []struct {
		score, earned int
		cooling       bool
		level         redline.Level
		want          int
	}{
		{5, 0, false, redline.Clear, 1}, {5, 0, true, redline.Clear, 0},
		{59, 5, false, redline.Clear, 0}, {100, 0, false, redline.Clear, 0},
		{59, 5, true, redline.Mild, -1}, {60, 0, false, redline.Mild, 0},
		{5, 0, false, redline.Severe, -10}, {90, 5, true, redline.Severe, -10},
		{-1, 0, false, redline.Clear, 0},
	} {
		if got := Delta(c.score, c.earned, c.cooling, c.level); got != c.want {
			t.Errorf("%+v gave %d", c, got)
		}
	}
}
