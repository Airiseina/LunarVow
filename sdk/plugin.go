// Package sdk defines the versioned contracts between LunarVow and its plugins.
// It depends only on the standard library so extensions can use it independently.
package sdk

import (
	"context"
	"encoding/json"
	"time"
)

const (
	ProtocolMajor = 1
	MaxPayload    = 1 << 20
	MaxState      = 64 << 10
)

type Kind string

const (
	ToolKind     Kind = "tool"
	WorkflowKind Kind = "workflow"
	SourceKind   Kind = "source"
	PlannerKind  Kind = "domain_planner"
)

type Effect string

const (
	Read  Effect = "read"
	Write Effect = "write"
)

type Permission string

const (
	ModelChat  Permission = "model:chat"
	StateRead  Permission = "state:read"
	StateWrite Permission = "state:write"
)

type Capability struct {
	Name          string          `json:"name"`
	Version       int             `json:"version"`
	Kind          Kind            `json:"kind"`
	InputSchema   json.RawMessage `json:"input_schema"`
	OutputSchema  json.RawMessage `json:"output_schema"`
	Effect        Effect          `json:"effect"`
	Resource      string          `json:"resource"`
	TimeoutMillis int             `json:"timeout_ms"`
}

type Manifest struct {
	ID                 string          `json:"id"`
	Version            string          `json:"version"`
	SDKMajor           int             `json:"sdk_major"`
	ConfigSchema       json.RawMessage `json:"config_schema"`
	StateSchemaVersion int             `json:"state_schema_version"`
	Provides           []Capability    `json:"provides"`
	Permissions        []Permission    `json:"permissions"`
}

// Invocation is assigned by the host. A transport can replace the scoped Host
// interface with callbacks authorized by an opaque context handle.
type Invocation struct {
	ID                string    `json:"invocation_id"`
	TicketID          int64     `json:"ticket_id,omitempty"`
	TurnID            string    `json:"turn_id,omitempty"`
	PluginVersion     string    `json:"plugin_version"`
	Capability        string    `json:"capability"`
	CapabilityVersion int       `json:"capability_version"`
	Deadline          time.Time `json:"deadline"`
}

type Error struct {
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
}

func (e Error) Error() string { return e.Code }

type State struct {
	Revision int64           `json:"revision"`
	Value    json.RawMessage `json:"value"`
}

type ModelRequest struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// Host grants only the callbacks and scope authorized for this invocation.
// For CompareAndSwapState, expected revision 0 means the key must be absent.
type Host interface {
	ModelCall(context.Context, ModelRequest) (string, error)
	GetState(context.Context, string) (State, error)
	CompareAndSwapState(context.Context, string, int64, json.RawMessage) (State, error)
}

type Plugin interface {
	Describe() Manifest
}

type Tool interface {
	Plugin
	Invoke(context.Context, Invocation, json.RawMessage, Host) (json.RawMessage, error)
}

type WorkflowInput struct {
	Goal          json.RawMessage `json:"goal"`
	CheckpointRef string          `json:"checkpoint_ref,omitempty"`
	ResultEvent   json.RawMessage `json:"result_event,omitempty"`
}

type StepStatus string

const (
	Completed      StepStatus = "completed"
	Waiting        StepStatus = "waiting"
	RetryableError StepStatus = "retryable_error"
	PermanentError StepStatus = "permanent_error"
)

type StepResult struct {
	Status        StepStatus      `json:"status"`
	Output        json.RawMessage `json:"output_json,omitempty"`
	ArtifactRefs  []string        `json:"artifact_refs,omitempty"`
	Checkpoint    json.RawMessage `json:"checkpoint,omitempty"`
	ExternalJobID string          `json:"external_job_id,omitempty"`
	NextPollAt    *time.Time      `json:"next_poll_at,omitempty"`
	Error         *Error          `json:"error,omitempty"`
}

type Workflow interface {
	Plugin
	Step(context.Context, Invocation, WorkflowInput, Host) (StepResult, error)
}

type SourceEvent struct {
	DedupKey   string          `json:"dedup_key"`
	Kind       string          `json:"kind"`
	OccurredAt time.Time       `json:"occurred_at"`
	Payload    json.RawMessage `json:"payload"`
}

type SourceBatch struct {
	Events     []SourceEvent   `json:"events"`
	NextCursor json.RawMessage `json:"next_cursor"`
}

type Source interface {
	Plugin
	// Poll reads from a committed cursor. The host commits the events and next
	// cursor together so retrying a poll cannot advance past lost events.
	Poll(ctx context.Context, call Invocation, committedCursor json.RawMessage, host Host) (SourceBatch, error)
}

type CapabilityRef struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

type PlanInput struct {
	Goal    json.RawMessage `json:"goal"`
	Allowed []CapabilityRef `json:"allowed"`
}

type Plan struct {
	Workflow CapabilityRef   `json:"workflow"`
	Input    json.RawMessage `json:"input"`
	Tools    []CapabilityRef `json:"tools"`
}

type DomainPlanner interface {
	Plugin
	Plan(context.Context, Invocation, PlanInput, Host) (Plan, error)
}
