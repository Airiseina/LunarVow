// Package pluginhost runs trusted tools that were registered at build time.
package pluginhost

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/store"
	"lunarvow/sdk"
)

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
var release = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type registeredTool struct {
	tool     sdk.Tool
	manifest sdk.Manifest
	grants   []sdk.Permission
}

type Service struct {
	state   store.Plugins
	gateway *model.Gateway
	tools   map[string]registeredTool
}

type PluginInfo struct {
	ID, Version string
	SDKMajor    int
	Enabled     bool
}

func New(state store.Plugins, gateway *model.Gateway) (*Service, error) {
	s := &Service{state: state, gateway: gateway, tools: make(map[string]registeredTool)}
	if err := s.register(demo{}, sdk.ModelChat, sdk.StateRead, sdk.StateWrite); err != nil {
		return nil, err
	}
	return s, nil
}

func schemaObject(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return len(raw) <= sdk.MaxPayload && json.Unmarshal(raw, &object) == nil && object != nil
}

func (s *Service) register(tool sdk.Tool, grants ...sdk.Permission) error {
	m := tool.Describe()
	if m.SDKMajor != sdk.ProtocolMajor {
		return sdk.Error{Code: "incompatible_protocol"}
	}
	if !identifier.MatchString(m.ID) || len(m.Version) > 48 || !release.MatchString(m.Version) ||
		m.StateSchemaVersion < 1 || !schemaObject(m.ConfigSchema) || len(m.Provides) == 0 {
		return sdk.Error{Code: "invalid_manifest"}
	}
	if _, exists := s.tools[m.ID]; exists {
		return sdk.Error{Code: "duplicate_plugin"}
	}
	seen := make(map[sdk.CapabilityRef]bool)
	for _, c := range m.Provides {
		ref := sdk.CapabilityRef{Name: c.Name, Version: c.Version}
		if c.Kind != sdk.ToolKind || !identifier.MatchString(c.Name) || c.Version < 1 || seen[ref] ||
			(c.Effect != sdk.Read && c.Effect != sdk.Write) || !identifier.MatchString(c.Resource) ||
			c.TimeoutMillis < 1 || c.TimeoutMillis > 10000 ||
			!schemaObject(c.InputSchema) || !schemaObject(c.OutputSchema) {
			return sdk.Error{Code: "invalid_capability"}
		}
		seen[ref] = true
	}
	for _, p := range grants {
		if !slices.Contains(m.Permissions, p) {
			return sdk.Error{Code: "undeclared_permission"}
		}
	}
	s.tools[m.ID] = registeredTool{tool: tool, manifest: m, grants: grants}
	return nil
}

func (p registeredTool) key() store.PluginKey {
	return store.PluginKey{ID: p.manifest.ID, Version: p.manifest.Version}
}

// RegisteredIDs is the compiled registry, independent of enable state or DB availability.
func (s *Service) RegisteredIDs() []string {
	ids := make([]string, 0, len(s.tools))
	for id := range s.tools {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (s *Service) List(ctx context.Context) ([]PluginInfo, error) {
	list := make([]PluginInfo, 0, len(s.tools))
	for _, p := range s.tools {
		i, err := s.state.Installation(ctx, p.key())
		if err != nil {
			return nil, err
		}
		list = append(list, PluginInfo{ID: i.ID, Version: i.Version, SDKMajor: p.manifest.SDKMajor, Enabled: i.Enabled})
	}
	slices.SortFunc(list, func(a, b PluginInfo) int { return strings.Compare(a.ID, b.ID) })
	return list, nil
}

func (s *Service) SetEnabled(ctx context.Context, id string, enabled bool, username string) error {
	p, ok := s.tools[id]
	if !ok {
		return sdk.Error{Code: "plugin_not_found"}
	}
	return s.state.SetEnabled(ctx, p.key(), enabled, username)
}

// Check invokes the registered smoke tool using fixed input from the host.
// This route is reserved for the admin console, outside the chat dispatcher.
func (s *Service) Check(ctx context.Context, id string) (DemoResult, error) {
	p, ok := s.tools[id]
	if !ok || id != demoID {
		return DemoResult{}, sdk.Error{Code: "plugin_not_found"}
	}
	i, err := s.state.Installation(ctx, p.key())
	if err != nil {
		return DemoResult{}, err
	}
	if !i.Enabled {
		return DemoResult{}, sdk.Error{Code: "not_enabled"}
	}
	c := p.manifest.Provides[0]
	call, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutMillis)*time.Millisecond)
	defer cancel()
	deadline, _ := call.Deadline()
	invocation := sdk.Invocation{ID: rand.Text(), PluginVersion: i.Version,
		Capability: c.Name, CapabilityVersion: c.Version, Deadline: deadline}
	out, err := p.tool.Invoke(call, invocation, json.RawMessage(`{}`), scopedHost{call, i, p.grants, s.state, s.gateway})
	if err != nil {
		return DemoResult{}, err
	}
	var result DemoResult
	if len(out) > sdk.MaxPayload || json.Unmarshal(out, &result) != nil || result.Runs < 1 {
		return DemoResult{}, sdk.Error{Code: "invalid_output"}
	}
	return result, nil
}

const smokeScope = "admin:smoke"

type scopedHost struct {
	lifetime context.Context
	instance store.PluginInstallation
	grants   []sdk.Permission
	state    store.Plugins
	gateway  *model.Gateway
}

func (h scopedHost) authorize(ctx context.Context, permission sdk.Permission) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !slices.Contains(h.grants, permission) {
		return sdk.Error{Code: "permission_denied"}
	}
	return h.lifetime.Err()
}

func (h scopedHost) ModelCall(ctx context.Context, req sdk.ModelRequest) (string, error) {
	if err := h.authorize(ctx, sdk.ModelChat); err != nil {
		return "", err
	}
	if req.Role != "chat" || len(req.Text) == 0 || len(req.Text) > 1024 {
		return "", sdk.Error{Code: "invalid_model_request"}
	}
	return h.gateway.PluginChat(h.lifetime, req.Text, func(ctx context.Context) bool {
		cx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		current, err := h.state.Installation(cx, h.instance.PluginKey)
		return err == nil && current.Enabled && current.Generation == h.instance.Generation
	})
}

func (h scopedHost) GetState(ctx context.Context, key string) (sdk.State, error) {
	if err := h.authorize(ctx, sdk.StateRead); err != nil {
		return sdk.State{}, err
	}
	if !identifier.MatchString(key) {
		return sdk.State{}, sdk.Error{Code: "invalid_state_key"}
	}
	return h.state.PluginState(h.lifetime, h.instance, smokeScope, key)
}

func (h scopedHost) CompareAndSwapState(ctx context.Context, key string, expected int64, value json.RawMessage) (sdk.State, error) {
	if err := h.authorize(ctx, sdk.StateWrite); err != nil {
		return sdk.State{}, err
	}
	if !identifier.MatchString(key) {
		return sdk.State{}, sdk.Error{Code: "invalid_state_key"}
	}
	return h.state.CompareAndSwapPluginState(h.lifetime, h.instance, smokeScope, key, expected, value)
}
