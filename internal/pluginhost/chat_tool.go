package pluginhost

import (
	"context"
	"net/http"
	"slices"

	"lunarvow/internal/store"
)

type ChatToolRequest struct {
	CommandID   string `json:"command_id"`
	TriggerID   string `json:"trigger_id"`
	Scope       string `json:"scope"`
	UserKey     string `json:"user_key"`
	Text        string `json:"text"`
	ImageBase64 string `json:"image_base64,omitempty"`
	ImageMIME   string `json:"image_mime,omitempty"`
	ImageURL    string `json:"image_url,omitempty"`
}
type ChatToolResponse struct {
	ReplyText   string `json:"reply_text"`
	QuoteOrigin bool   `json:"quote_origin,omitempty"`
	Error       string `json:"error,omitempty"`
}

// CallChatTool performs no model calls and rechecks administrative authorization.
func (s *ExternalService) CallChatTool(ctx context.Context, pluginID, triggerID string, req ChatToolRequest) (ChatToolResponse, error) {
	var out ChatToolResponse
	repo, err := s.Platform(ctx)
	if err != nil {
		return out, err
	}
	p, err := repo.Plugin(ctx, pluginID)
	if err != nil {
		return out, err
	}
	if !p.Enabled {
		return out, store.ErrPluginDisabled
	}
	if p.Mode != "http" || !slices.Contains(p.GrantedCapabilities, "chat_tool") {
		return out, store.InputError("插件未获聊天指令工具授权或不是 HTTP 模式")
	}
	known := slices.ContainsFunc(p.ChatTriggers, func(t store.PluginChatTrigger) bool { return t.ID == triggerID })
	if !known || !ValidPluginID(triggerID) {
		return out, store.InputError("插件未声明此聊天指令")
	}
	req.TriggerID = triggerID
	err = s.httpPlugin(ctx, p.EndpointURL, p.EndpointToken, http.MethodPost, "chat-tools/"+triggerID, req, &out)
	return out, err
}
