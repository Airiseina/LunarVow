package qqruntime

import "testing"

func TestWakeGroupsIsBufferedAndNonblocking(t *testing.T) {
	s := NewBackgroundSignals()
	for range 100 {
		s.WakeGroups()
	}
	if cap(s.Groups) != 1 || len(s.Groups) != 1 {
		t.Fatal("wake signal must coalesce", cap(s.Groups), len(s.Groups))
	}
	<-s.Groups
	s.WakeGroups()
	if len(s.Groups) != 1 {
		t.Fatal("drained wake cannot be reused")
	}
}
