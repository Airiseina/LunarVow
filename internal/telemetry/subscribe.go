package telemetry

import "time"

// Delta is a read-only batch shared by subscribers. A consumer that misses
// an interval receives Reset and must refresh via List.
type Delta struct {
	Upserts []TraceSummary `json:"upserts,omitempty"`
	Removed []string       `json:"removed,omitempty"`
	Reset   bool           `json:"reset,omitempty"`
}

func (p *TraceProjector) Subscribe() (<-chan Delta, func()) {
	ch := make(chan Delta, 1)
	p.mu.Lock()
	p.subscribers[ch] = struct{}{}
	p.mu.Unlock()
	return ch, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, ok := p.subscribers[ch]; ok {
			delete(p.subscribers, ch)
			close(ch)
		}
	}
}

// Called under p.mu. Allocate no queue and run no timer without subscribers.
func (p *TraceProjector) changed(id string) {
	if len(p.subscribers) == 0 || p.reset {
		return
	}
	if p.dirty == nil {
		p.dirty = make(map[string]bool)
		time.AfterFunc(200*time.Millisecond, p.publish)
	}
	p.dirty[id] = true
	if len(p.dirty) > recentLimit+errorLimit {
		p.reset = true
	}
}

func (p *TraceProjector) publish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := Delta{Reset: p.reset}
	if !d.Reset {
		now := time.Now()
		for id := range p.dirty {
			if e := p.entries[id]; e != nil {
				d.Upserts = append(d.Upserts, e.summary(now))
			} else {
				d.Removed = append(d.Removed, id)
			}
		}
	}
	p.dirty = nil
	p.reset = false
	for ch := range p.subscribers {
		select {
		case ch <- d:
		default:
			// Only publish writes to the channel, under p.mu. After draining
			// the stale item (or observing a concurrent read) it has space.
			select {
			case <-ch:
			default:
			}
			ch <- Delta{Reset: true}
		}
	}
}
