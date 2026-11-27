package pluginhost

import (
	"context"
	"encoding/json"

	"lunarvow/sdk"
)

const demoID = "example"
const demoCapability = "example.health"

type demo struct{}

// DemoResult contains a host-confirmed model call and the plugin's own counter.
type DemoResult struct {
	Runs int64 `json:"runs"`
}

func (demo) Describe() sdk.Manifest {
	const emptySchema = `{"type":"object","additionalProperties":false}`
	return sdk.Manifest{
		ID: demoID, Version: "0.1.0", SDKMajor: sdk.ProtocolMajor, StateSchemaVersion: 1,
		ConfigSchema: json.RawMessage(emptySchema),
		Provides: []sdk.Capability{{Name: demoCapability, Version: 1, Kind: sdk.ToolKind,
			InputSchema:  json.RawMessage(emptySchema),
			OutputSchema: json.RawMessage(`{"type":"object","properties":{"runs":{"type":"integer","minimum":1}},"required":["runs"],"additionalProperties":false}`),
			Effect:       sdk.Write, Resource: "model", TimeoutMillis: 10000}},
		Permissions: []sdk.Permission{sdk.ModelChat, sdk.StateRead, sdk.StateWrite},
	}
}

func (demo) Invoke(ctx context.Context, _ sdk.Invocation, input json.RawMessage, host sdk.Host) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(input, &object); err != nil || object == nil || len(object) != 0 {
		return nil, sdk.Error{Code: "invalid_input"}
	}
	state, err := host.GetState(ctx, "runs")
	if err != nil {
		return nil, err
	}
	var runs int64
	if state.Revision != 0 {
		if err = json.Unmarshal(state.Value, &runs); err != nil || runs < 1 {
			return nil, sdk.Error{Code: "invalid_state"}
		}
	}
	if _, err = host.ModelCall(ctx, sdk.ModelRequest{Role: "chat", Text: "Reply with OK."}); err != nil {
		return nil, err
	}
	result := DemoResult{Runs: runs + 1}
	value, err := json.Marshal(result.Runs)
	if err != nil {
		return nil, err
	}
	if _, err = host.CompareAndSwapState(ctx, "runs", state.Revision, value); err != nil {
		return nil, err
	}
	return json.Marshal(result)
}
