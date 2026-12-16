package gateway

import (
	"context"
	"encoding/json"
	"time"

	"lunarvow/internal/store"
)

type Store interface {
	LookupGatewayPlatformByTokenHash(context.Context, string) (store.GatewayPlatform, error)
	GetGatewayPlatformBySourceID(context.Context, string) (store.GatewayPlatform, error)
	RecordGatewayHandshake(context.Context, store.GatewayPlatform) error
	UpdateGatewayPresence(context.Context, string, bool, json.RawMessage) error
	LoadGatewayResumePoints(context.Context, string) ([]store.GatewayResumePoint, error)
	RecordChannelInboxEvent(context.Context, store.ChannelInboxEvent) (store.ChannelInboxResult, error)
	CloseChannelWindow(context.Context, store.ChannelWindowEnd) (store.ChannelInboxResult, error)
}

var _ Store = (*store.Store)(nil)

type PlatformSession interface {
	SourceID() string
	Platform() string
	Protocol() string
	AccountID() string
	StoreID() string
	InstanceID() string
	EffectiveCapabilities() []string
	HasCapability(string) bool
	SendDM(context.Context, OutboundRequest) (OutboundResult, error)
	GetDelivery(context.Context, string, string) (OutboundResult, error)
	InspectVideo(context.Context, VideoRef, time.Duration) (InspectEvidence, error)
	BrowseFeed(context.Context, BrowseRequest) (BrowseResult, error)
	ResetCircuit(context.Context, string, int64) error
	Close(string) error
}

type InboundMessage struct {
	SourceID, Platform, AccountID, ThreadKey, ThreadID, EventID, PeerID, PeerName, WireEventID, WindowID string
	Ordinal                                                                                              int64
	Seq, MsgKey, Kind, Text, Eligibility                                                                 string
	Attachments                                                                                          json.RawMessage
	OccurredAt                                                                                           *time.Time
	Revoked, WindowClosed                                                                                bool
}

type ReplyTarget struct {
	PeerID     string    `json:"peer_id"`
	MsgKey     string    `json:"msg_key"`
	Seq        string    `json:"seq"`
	OccurredAt time.Time `json:"occurred_at"`
}

type OutboundRequest struct {
	ActionID, IdempotencyKey, PeerID, Text string
	ExpiresAt                              time.Time
	ReplyTo                                ReplyTarget
	MediaRef                               *VideoRef
}

type OutboundResult struct {
	ActionID, Outcome, PlatformMessageID, Code string
	ReceiptJSON                                json.RawMessage
	Retryable                                  bool
	RetryAfterMS                               int64
}

type VideoRef struct {
	Platform string `json:"platform"`
	BVID     string `json:"bvid"`
	AID      string `json:"aid"`
	URL      string `json:"url"`
	Page     int64  `json:"page"`
}

type VideoMetadata struct {
	AID, BVID, CID, Title, Description, Author, Visibility string
	Page                                                   int64
	AuthorID                                               string `json:"author_id"`
	DurationMS                                             int64  `json:"duration_ms"`
}

type Outline struct {
	Title       string
	Timestamp   int64
	PartOutline []struct {
		Timestamp int64
		Content   string
	} `json:"part_outline"`
}

type SubtitleLine struct {
	From, To float64
	Content  string
}

type Comment struct {
	ID, Text, Scope  string
	Likes            int64
	SummaryCandidate bool `json:"summary_candidate"`
}

type DanmakuCluster struct {
	Text       string `json:"text"`
	ProgressMS int64  `json:"progress_ms"`
	Count      int    `json:"count"`
}

type StageReport struct {
	Stage, Status, Code string
	Truncated           bool
}

type InspectEvidence struct {
	Video           VideoMetadata    `json:"video"`
	OfficialSummary string           `json:"official_summary"`
	Outline         []Outline        `json:"outline"`
	SubtitleLines   []SubtitleLine   `json:"subtitle_lines"`
	TopComments     []Comment        `json:"top_comments"`
	SummaryComments []Comment        `json:"summary_comments"`
	DanmakuClusters []DanmakuCluster `json:"danmaku_clusters"`
	Partial         bool             `json:"partial"`
	Reports         []StageReport    `json:"reports"`
	FetchedAt       time.Time        `json:"fetched_at"`
}

type BrowseItem struct {
	ExternalID  string           `json:"external_id"`
	Kind        string           `json:"kind"`
	Title       string           `json:"title"`
	URL         string           `json:"url"`
	Author      string           `json:"author"`
	Text        string           `json:"text"`
	Tags        []string         `json:"tags"`
	PublishedAt time.Time        `json:"published_at"`
	Metrics     map[string]int64 `json:"metrics"`
}

type BrowseRequest struct {
	Limit   int
	Cursor  string
	Options json.RawMessage
}

type BrowseResult struct {
	Items      []BrowseItem `json:"items"`
	NextCursor string       `json:"next_cursor"`
}

type CircuitStatus struct {
	Bucket   string     `json:"bucket"`
	State    string     `json:"state"`
	Reason   string     `json:"reason"`
	Revision int64      `json:"revision"`
	Until    *time.Time `json:"until"`
}

type HealthSnapshot struct {
	State, Auth, Baseline string
	Circuits              []CircuitStatus
	PendingEvents         int64      `json:"pending_events"`
	LastPollAt            *time.Time `json:"last_poll_at"`
}

type PlatformAlert struct {
	SourceID, Platform, AccountID, Scope, Previous, Current, Reason, PeerID string
	Until                                                                   *time.Time
	Revision                                                                int64
}
