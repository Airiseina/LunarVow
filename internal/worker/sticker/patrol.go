package sticker

import (
	"context"
	"encoding/json"
	"errors"

	"lunarvow/internal/jsonobject"
)

type PatrolCandidate struct {
	ID           int64    `json:"id"`
	Revision     int64    `json:"-"`
	Tags         []string `json:"tags"`
	Description  string   `json:"description"`
	OldScore     int      `json:"old_score"`
	UseCount     int      `json:"use_count"`
	AgeDays      int      `json:"age_days"`
	UsedRecently bool     `json:"used_recently"`
}
type PatrolReview struct {
	ID          int64  `json:"id"`
	TasteScore  int    `json:"taste_score"`
	DuplicateOf int64  `json:"duplicate_of"`
	Reason      string `json:"reason"`
}
type PatrolFunc func(context.Context, string, []string, []PatrolCandidate) ([]PatrolReview, error)

func ValidatePatrol(items []PatrolReview, candidates []PatrolCandidate) error {
	if len(items) != len(candidates) {
		return errors.New("巡视结果未覆盖本批表情")
	}
	expected := map[int64]bool{}
	for _, c := range candidates {
		expected[c.ID] = true
	}
	seen := map[int64]bool{}
	for _, r := range items {
		if !expected[r.ID] || seen[r.ID] || r.TasteScore < 1 || r.TasteScore > 10 || r.DuplicateOf < 0 || r.DuplicateOf == r.ID || r.DuplicateOf > 0 && !expected[r.DuplicateOf] {
			return errors.New("巡视结果包含无效编号、分数或重复项")
		}
		seen[r.ID] = true
	}
	return nil
}
func ParsePatrol(raw string, candidates []PatrolCandidate) ([]PatrolReview, error) {
	object, err := jsonobject.Extract(raw)
	if err != nil {
		return nil, err
	}
	var result struct {
		Items []PatrolReview `json:"items"`
	}
	if err = json.Unmarshal([]byte(object), &result); err != nil {
		return nil, errors.New("巡视 JSON 格式无效")
	}
	if err = ValidatePatrol(result.Items, candidates); err != nil {
		return nil, err
	}
	for i := range result.Items {
		result.Items[i].Reason = Bound(result.Items[i].Reason, 50)
	}
	return result.Items, nil
}
