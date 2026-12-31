package chat

import "sync"

const MediaComplaint = "这啥垃圾网络"
const MediaRecoveryHint = "之前连着好几次没加载出来，刚已经恢复了，顺口带一句类似“网好了”或“这啥垃圾网终于好了”即可，别用生硬的看图成功提示。"
const maxMediaThreads = 512

type mediaState struct {
	consecutiveFailures int
	complained          bool
	last                uint64
}

// MediaReadTracker keeps only unfinished streaks. Its zero value is usable.
type MediaReadTracker struct {
	mu       sync.Mutex
	states   map[string]mediaState
	sequence uint64
}

func (r *MediaReadTracker) OnFailure(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.states == nil {
		r.states = make(map[string]mediaState)
	}
	s, exists := r.states[key]
	if !exists && len(r.states) >= maxMediaThreads {
		var oldest string
		age := r.sequence
		for k, v := range r.states {
			if v.last <= age {
				oldest, age = k, v.last
			}
		}
		delete(r.states, oldest)
	}
	r.sequence++
	s.last = r.sequence
	s.consecutiveFailures++
	r.states[key] = s
	return s.consecutiveFailures == 5
}

func (r *MediaReadTracker) ConfirmComplained(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.states[key]; s.consecutiveFailures >= 5 {
		s.complained = true
		r.states[key] = s
	}
}

func (r *MediaReadTracker) NeedsRecoveryHint(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.states[key].complained
}

func (r *MediaReadTracker) OnSuccess(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	recovered := r.states[key].complained
	delete(r.states, key)
	return recovered
}

var qqMedia MediaReadTracker
