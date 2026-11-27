package task

import "testing"

func TestOnlyExternalQuestionsUseRouter(t *testing.T) {
	for _, line := range []string{"周末要不要一起打游戏？", "你今年喜欢什么？", "我们什么时候再聊？", "有哪些事让你开心？", "什么是友谊？"} {
		if MayNeedLookup(line) {
			t.Errorf("casual chat entered the search router: %s", line)
		}
	}
	for _, line := range []string{"今天东京天气怎么样，适合穿我那件风衣吗？", "周末有哪些公开展览？", "帮我查一下演出票价"} {
		if !MayNeedLookup(line) {
			t.Errorf("live query skipped search: %s", line)
		}
	}
}
