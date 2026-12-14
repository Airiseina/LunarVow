package model

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	prompts "lunarvow/internal/prompt"
	"lunarvow/internal/worker/sticker"
)

// A patrol uses one summary request; it never loads image bytes or invokes vision.
func (g *Gateway) PatrolStickers(ctx context.Context, personality string, interests []string, candidates []sticker.PatrolCandidate) ([]sticker.PatrolReview, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	r, err := g.Active(ctx)
	if err != nil {
		return nil, err
	}
	persona, err := g.ActivePersona(ctx)
	if err != nil {
		return nil, err
	}
	personality = strings.TrimSpace(persona.VisionTaste)
	if personality == "" {
		personality = persona.Core
	}
	input, _ := json.Marshal(struct {
		Personality string                    `json:"personality"`
		Interests   []string                  `json:"interests"`
		Candidates  []sticker.PatrolCandidate `json:"candidates"`
	}{personality, interests, candidates})
	instruction := prompts.StickerPatrol
	var reviews []sticker.PatrolReview
	_, err = g.generate(ctx, Call{Operation: "sticker.patrol", Lane: "sticker", Revision: r.ID, Role: "summary", Purpose: "memory", Personality: persona.Version, Target: r.Bindings["summary"]}, []Message{{Role: "system", Text: instruction}, {Role: "user", Text: string(input)}}, 1500, 1, 55*time.Second, func(c context.Context) bool { return c.Err() == nil }, func(text string) error {
		var e error
		reviews, e = sticker.ParsePatrol(text, candidates)
		return e
	})
	return reviews, err
}
