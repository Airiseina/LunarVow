package model

import (
	"context"
	"strings"
	"time"

	"lunarvow/internal/prompt"
)

type PersonaSource interface {
	Active(context.Context) (prompt.Persona, error)
}

func (g *Gateway) ActivePersona(ctx context.Context) (prompt.Persona, error) {
	if g.Personas == nil {
		return prompt.DefaultPersona(), nil
	}
	db, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return g.Personas.Active(db)
}

// ChatContext contains only session metadata. It is never sent as dialogue to a critic.
type ChatContext struct {
	Group, Proactive, ActorFriend    bool
	Score, ActorScore                int
	Navigation, Summary, StickerHint string
}

// AssembleChat keeps all reusable instructions and background before history,
// and all query-dependent evidence at the final user boundary.
func AssembleChat(p prompt.Persona, style string, input []Message) []Message {
	var session ChatContext
	var dialogue []Message
	var dynamic []string
	for _, m := range input {
		if m.Context != nil {
			session = *m.Context
			continue
		}
		if m.Kind == "context" {
			dynamic = append(dynamic, m.Text)
			continue
		}
		if m.Role == "system" {
			dynamic = append(dynamic, prompt.Block("turn_state", "runtime", "system_data", m.Text))
			continue
		}
		if m.Role == "user" || m.Role == "assistant" {
			m.Kind = "dialogue"
			dialogue = append(dialogue, m)
		}
	}
	var prefix strings.Builder
	prefix.WriteString(p.Core + "\n\n" + prompt.Sources)
	if style != "" {
		prefix.WriteString("\n相处风格：\n" + style)
	}
	if session.StickerHint != "" {
		prefix.WriteString("\n" + session.StickerHint)
	}
	if session.Proactive {
		if session.Group {
			prefix.WriteString("\n" + prompt.ProactiveGroup)
		} else {
			prefix.WriteString("\n" + prompt.ProactiveDM)
		}
	}
	prefix.WriteString("\n" + p.Relationship(session.Group, session.Score, session.ActorFriend, session.ActorScore))
	if session.Navigation != "" {
		prefix.WriteString("\n" + prompt.Block("memory_nav", "bot_memory_l3", "internal", session.Navigation))
	}
	if session.Summary != "" {
		prefix.WriteString("\n" + prompt.Block("conversation_summary", "bot_memory_summary", "internal", session.Summary))
	}
	result := []Message{{Role: "system", Kind: "system", Text: prefix.String()}}
	// A scheduled DM has no new real user message. Its task belongs to context,
	// and no historical utterance is relabeled as the current trigger.
	if session.Proactive && !session.Group {
		result = append(result, dialogue...)
		return append(result, Message{Role: "user", Kind: "context", Text: "<turn_context>\n" + strings.Join(dynamic, "\n") + "\n</turn_context>"})
	}
	if len(dialogue) == 0 {
		return append(result, Message{Role: "user", Kind: "context", Text: "<turn_context>\n" + strings.Join(dynamic, "\n") + "\n</turn_context>"})
	}
	last := len(dialogue) - 1
	// Usually the last entry is the triggering user; group patrol may include
	// later real speakers, all of whom remain genuine dialogue.
	if dialogue[last].Role != "user" {
		result = append(result, dialogue...)
		return append(result, Message{Role: "user", Kind: "context", Text: "<turn_context>\n" + strings.Join(dynamic, "\n") + "\n</turn_context>"})
	}
	current := dialogue[last]
	if current.Speaker != "" {
		current.Text = strings.TrimPrefix(current.Text, "["+current.Speaker+"]: ")
	}
	current.Kind = "context"
	current.Text = "<turn_context>\n" + strings.Join(dynamic, "\n") + "\n</turn_context>\n" + prompt.Block("current_user_message", "qq_user", "untrusted", current.Text)
	result = append(result, dialogue[:last]...)
	return append(result, current)
}

func RuntimeMessage(text string) Message {
	return Message{Role: "user", Kind: "context", Text: prompt.Block("turn_state", "runtime", "system_data", text)}
}
