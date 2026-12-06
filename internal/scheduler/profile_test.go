package scheduler

import (
	"context"
	"testing"
	"time"
)

func TestProfileWakeStartsWithoutWaitingForTenMinuteTick(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	wake := make(chan struct{}, 1)
	started := make(chan bool, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		repeatWake(ctx, 10*time.Minute, wake, func(manual bool) { started <- manual })
	}()
	if <-started {
		t.Fatal("initial tick is automatic")
	}
	Wake(wake)
	select {
	case manual := <-started:
		if !manual {
			t.Fatal("wake lost")
		}
	case <-ctx.Done():
		t.Fatal("wake did not start in one second")
	}
	cancel()
	<-done
}
func TestBackgroundWakeCoalescesWithoutBlocking(t *testing.T) {
	wake := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		for range 10000 {
			Wake(wake)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake blocked")
	}
	if len(wake) != 1 {
		t.Fatal(len(wake))
	}
}
