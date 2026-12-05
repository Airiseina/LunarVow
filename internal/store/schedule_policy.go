package store

import "lunarvow/internal/qq"

func disabledGroupIDs(p qq.Policy) []string {
	ids := []string{}
	for id, disabled := range p.DisabledGroups {
		if disabled {
			ids = append(ids, id)
		}
	}
	return ids
}
