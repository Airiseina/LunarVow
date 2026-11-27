// Package affinity owns the deterministic QQ relationship scoring rules.
package affinity

import "lunarvow/internal/redline"

const (
	Initial    = 5
	Familiar   = 60
	DailyLimit = 5
)

// A group consisting entirely of familiar friends starts at the participation threshold.
func InitialGroup(familiarFriends, otherMembers int) int {
	if otherMembers <= 0 {
		return Initial
	}
	return Initial + (Familiar-Initial)*min(familiarFriends, otherMembers)/otherMembers
}

func Delta(score, earnedToday int, cooling bool, level redline.Level) int {
	if score < 0 {
		return 0
	}
	switch level {
	case redline.Severe:
		return -10
	case redline.Mild:
		if score < Familiar {
			return -1
		}
	default:
		if !cooling && earnedToday < DailyLimit && score < 100 {
			return 1
		}
	}
	return 0
}
