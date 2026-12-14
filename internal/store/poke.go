package store

import "lunarvow/internal/qq"

func isPokeMessage(m qq.Message) bool {
	for _, seg := range m.Segments {
		if seg.Type == "poke" {
			return true
		}
	}
	return false
}
