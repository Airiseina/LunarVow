package chat

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func TestMediaReadTracker(t *testing.T) {
	var r MediaReadTracker
	for i := 1; i <= 8; i++ {
		if r.OnFailure("a") != (i == 5) {
			t.Fatal(i)
		}
		if i == 5 {
			r.ConfirmComplained("a")
		}
		if r.OnFailure("b") || r.OnSuccess("b") {
			t.Fatal("cross-thread effect")
		}
	}
	if !r.NeedsRecoveryHint("a") || !r.OnSuccess("a") || r.OnSuccess("a") {
		t.Fatal("recovery")
	}
	for range 5 {
		r.OnFailure("a")
	}
	if r.OnSuccess("a") {
		t.Fatal("unconfirmed complaint")
	}
	for i := range 2 * maxMediaThreads {
		r.OnFailure(strconv.Itoa(i))
	}
	if len(r.states) != maxMediaThreads {
		t.Fatal(len(r.states))
	}
}
func TestConcurrentMediaFailure(t *testing.T) {
	var r MediaReadTracker
	var count atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if r.OnFailure("a") {
				count.Add(1)
				r.ConfirmComplained("a")
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 || !r.OnSuccess("a") {
		t.Fatal(count.Load())
	}
}
