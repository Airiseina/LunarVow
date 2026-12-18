package qq

import (
	"fmt"
	"math"
	"strings"
	"time"
)

type GroupRhythm struct {
	JudgeMode              string `json:"judge_mode"`
	AdaptiveDebounceMaxSec int    `json:"adaptive_debounce_max_sec"`
	ActiveAt60Sec          int    `json:"active_at_60_sec"`
	ActiveAt100Sec         int    `json:"active_at_100_sec"`
	PatrolAt60Sec          int    `json:"patrol_at_60_sec"`
	PatrolAt100Sec         int    `json:"patrol_at_100_sec"`
	DebounceSec            int    `json:"debounce_sec"`
	ScoreThreshold         int    `json:"score_threshold"`
}

func (c GroupRhythm) Valid() bool {
	return (c.JudgeMode == "llm_mind" || c.JudgeMode == "heuristic") && c.AdaptiveDebounceMaxSec >= 1 && c.AdaptiveDebounceMaxSec <= 60 && c.ActiveAt60Sec >= 10 && c.ActiveAt60Sec <= 7200 && c.ActiveAt100Sec >= 10 && c.ActiveAt100Sec <= 7200 && c.PatrolAt60Sec >= 10 && c.PatrolAt60Sec <= 7200 && c.PatrolAt100Sec >= 5 && c.PatrolAt100Sec <= 7200 && c.DebounceSec >= 1 && c.DebounceSec <= 30 && c.ScoreThreshold >= 10 && c.ScoreThreshold <= 100
}
func rhythmSeconds(score, a, b int) time.Duration {
	t := float64(max(60, min(100, score))-60) / 40
	return time.Duration(math.Round(float64(a)+t*float64(b-a))) * time.Second
}
func ActiveWindowDuration(score int, c GroupRhythm) time.Duration {
	return rhythmSeconds(score, c.ActiveAt60Sec, c.ActiveAt100Sec)
}
func PatrolInterval(score int, c GroupRhythm) time.Duration {
	return rhythmSeconds(score, c.PatrolAt60Sec, c.PatrolAt100Sec)
}

type GroupCandidate struct {
	Visual, BotFollowUp, CalledBot, Question                                           bool
	OtherReply, TwoPartyChatter                                                        bool
	QuotedBot, SameTopic, Friend, Substantial, Interest, Water, OtherMention, Answered bool
	FriendScore, RecentReplies                                                         int
	SinceBot                                                                           time.Duration
}

func ScoreGroupCandidate(c GroupCandidate) (int, string) {
	score := 0
	details := []string{}
	add := func(label string, n int) { score += n; details = append(details, fmt.Sprintf("%s%+d", label, n)) }
	add("活跃窗口", 15)
	if c.QuotedBot {
		add("引用机器人", 45)
	}
	if c.SameTopic {
		add("延续话题", 25)
	}
	if c.Friend {
		if c.FriendScore >= 60 {
			add("熟悉好友", 16)
		} else {
			add("好友", 8)
		}
	}
	if c.Substantial {
		add("实质内容", 12)
	}
	if c.Visual {
		add("分享图片", 24)
	}
	if c.Substantial && c.Friend && c.FriendScore >= 60 && !c.SameTopic && !c.Question && !c.Visual && !c.Interest && !c.BotFollowUp && !c.CalledBot && !c.QuotedBot {
		add("熟人分享", 9)
	}
	if c.Question {
		add("实质提问", 24)
	}
	if c.BotFollowUp {
		add("紧接机器人续话", 20)
	}
	if c.CalledBot {
		add("直接喊名", 25)
	}
	if c.Interest {
		add("公开兴趣", 15)
	}
	if c.Water {
		add("水词或重复", -60)
	}
	if c.OtherMention {
		add("他人点对点对话", -60)
	} else if c.OtherReply {
		add("引用他人", -35)
	}
	if c.TwoPartyChatter {
		add("二人交替互聊", -20)
	}
	if c.Answered {
		add("问题已有回答", -40)
	}
	if !c.BotFollowUp && !c.QuotedBot && !c.CalledBot {
		if c.SinceBot < 12*time.Second {
			add("刚刚发言", -28)
		} else if c.SinceBot < 30*time.Second {
			add("近期发言", -16)
		} else if c.SinceBot < time.Minute {
			add("近期发言", -8)
		}
	}
	if c.RecentReplies > 0 {
		add("两分钟发言密度", -12*c.RecentReplies)
	}
	return score, strings.Join(details, "；")
}

// Actors are newest first; an empty actor marks a message directed at the bot.
func TwoPartyChatter(actors []string) bool {
	if len(actors) < 3 || actors[0] == "" || actors[1] == "" || actors[0] == actors[1] {
		return false
	}
	return actors[2] == actors[0]
}

func EffectiveThreshold(base int, share float64, since time.Duration, ignored int) int {
	pressure := 16*share*share + 14*math.Exp(-since.Seconds()/25) + 18*(1-math.Exp(-float64(ignored)/2))
	return min(100, base+int(math.Round(pressure)))
}
