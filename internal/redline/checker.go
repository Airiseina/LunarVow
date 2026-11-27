// Package redline classifies message content before admission and delivery.
package redline

import "strings"

type Level int

const (
	Clear Level = iota
	Mild
	Severe
)

type RedlineChecker interface {
	Check(text string) Level
}

// Empty term lists leave the hook inactive. Severe matches take precedence.
type Terms struct {
	Mild   []string `json:"mild_terms"`
	Severe []string `json:"severe_terms"`
}

func (t Terms) Check(text string) Level {
	for _, term := range t.Severe {
		if term != "" && strings.Contains(text, term) {
			return Severe
		}
	}
	for _, term := range t.Mild {
		if term != "" && strings.Contains(text, term) {
			return Mild
		}
	}
	return Clear
}
