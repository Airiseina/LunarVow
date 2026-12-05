package memory

import (
	"strings"
	"time"
)

type Schedule struct {
	Kind    string    `json:"kind"`
	FireAt  time.Time `json:"fire_at"`
	Summary string    `json:"summary"`
	Target  string    `json:"target"`
}
type Anniversary struct {
	Kind     string `json:"kind"`
	Calendar string `json:"calendar"`
	Month    int    `json:"month"`
	Day      int    `json:"day"`
	Leap     bool   `json:"leap,omitempty"`
}
type PendingSchedule struct {
	ID      int64     `json:"id"`
	Summary string    `json:"summary"`
	FireAt  time.Time `json:"fire_at"`
}

func (s Schedule) Valid(now time.Time, kind string) bool {
	return (s.Kind == "reminder" || s.Kind == "self_timer") && s.Target == kind && !s.FireAt.Before(now.Add(time.Minute)) && !s.FireAt.After(now.Add(60*24*time.Hour)) && strings.TrimSpace(s.Summary) != "" && len([]rune(s.Summary)) <= 300 && !HardSensitive(s.Summary)
}
