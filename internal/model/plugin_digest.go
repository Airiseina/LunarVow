package model

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"lunarvow/internal/jsonobject"
)

// PluginDigestRequest contains only material supplied by the scoped plugin.
type PluginDigestRequest struct {
	System     string `json:"system"`
	User       string `json:"user"`
	MaxTokens  int    `json:"max_tokens,omitempty"`
	JSONObject bool   `json:"json_object,omitempty"`
	Operation  string `json:"operation,omitempty"`
}
type PluginDigestResult struct {
	Text string `json:"text"`
}

var pluginDigestTag = regexp.MustCompile(`^[a-z0-9._-]{1,48}$`)

// DigestPlugin uses the panel digest binding and never loads chat memories or personas.
func (g *Gateway) DigestPlugin(ctx context.Context, req PluginDigestRequest) (PluginDigestResult, error) {
	if strings.TrimSpace(req.User) == "" {
		return PluginDigestResult{}, errors.New("plugin digest user is required")
	}
	if len(req.System) > 16<<10 || len(req.User) > 128<<10 {
		return PluginDigestResult{}, errors.New("plugin digest system exceeds 16 KiB or user exceeds 128 KiB")
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = 4096
	}
	req.MaxTokens = min(8192, max(128, req.MaxTokens))
	op := "plugin.digest"
	if pluginDigestTag.MatchString(req.Operation) {
		op += "." + req.Operation
	}
	text, err := g.SubmitDigest(ctx, func(call context.Context) (string, error) {
		rev, err := g.Active(call)
		if err != nil {
			return "", err
		}
		messages := []Message{}
		if req.System != "" {
			messages = append(messages, Message{Role: "system", Text: req.System})
		}
		messages = append(messages, Message{Role: "user", Text: req.User})
		var validate []func(string) error
		if req.JSONObject {
			validate = append(validate, func(text string) error {
				object, err := jsonobject.Extract(text)
				if err != nil {
					return err
				}
				if !json.Valid([]byte(object)) {
					return Failure{Code: "invalid_json_object"}
				}
				return nil
			})
		}
		out, err := g.generate(call, Call{Operation: op, Revision: rev.ID, Role: "digest", Purpose: "plugin", Target: DigestTarget(rev.Bindings)}, messages, req.MaxTokens, 1, 180*time.Second, func(c context.Context) bool { return c.Err() == nil }, validate...)
		return out.Text, err
	})
	return PluginDigestResult{Text: text}, err
}
