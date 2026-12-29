package store

import (
	"fmt"
	"testing"
	"time"

	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/model"
)

func TestMemoryRetryDelay(t *testing.T) {
	for _, tc := range []struct {
		cause   error
		minutes []int
	}{
		{model.Failure{Code: "rate_limited"}, []int{2, 5, 15, 30, 30}},
		{retriever.ProviderError{Status: 429}, []int{2, 5, 15, 30, 30}},
		{fmt.Errorf("tree: %w", model.Failure{Code: "provider_unavailable"}), []int{10, 15, 30, 30, 30}},
		{retriever.ProviderError{Status: 503}, []int{10, 15, 30, 30, 30}},
	} {
		for failures, minutes := range tc.minutes {
			if got := memoryRetryDelay(failures, tc.cause); got != time.Duration(minutes)*time.Minute {
				t.Fatalf("after %d previous failures, %v: %v", failures, tc.cause, got)
			}
		}
	}
}
