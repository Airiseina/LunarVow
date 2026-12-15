package pluginrunner

import (
	"context"
	"errors"
)

type CallbackRequest struct {
	BotBaseURL  string `json:"bot_base_url"`
	PluginToken string `json:"plugin_token"`
}

// UpdateCallback persists credentials before restarting; stopped plugins stay stopped.
func (m *Manager) UpdateCallback(ctx context.Context, id string, in CallbackRequest) error {
	if !HTTPURL(in.BotBaseURL) || in.PluginToken == "" {
		return errors.New("callback URL and plugin token are required")
	}
	p, err := m.get(id, false)
	if err != nil {
		return err
	}
	p.op.Lock()
	defer p.op.Unlock()
	p.mu.Lock()
	old := p.state
	p.state.BotBaseURL, p.state.PluginToken = in.BotBaseURL, in.PluginToken
	running := p.state.DesiredState == "running"
	p.mu.Unlock()
	p.logs.mu.Lock()
	p.logs.secrets = append(p.logs.secrets, in.PluginToken)
	p.logs.mu.Unlock()
	if err = m.save(p); err != nil {
		p.mu.Lock()
		p.state = old
		p.mu.Unlock()
		return err
	}
	if running {
		m.stopProcess(p)
		return m.startProcess(ctx, p)
	}
	return nil
}
