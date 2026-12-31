package gateway

import (
	"context"
	"encoding/json"
	"time"

	"lunarvow/internal/qq"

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
	videoAttempt, videoOK                                                                                bool
	sharedBindingID                                                                                      string
	memoryEpoch                                                                                          int64
	candidates                                                                                           []qq.VideoCard
	selected                                                                                             *qq.VideoCard
	note                                                                                                 string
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
	AllowReplied                           bool
	ActionID, IdempotencyKey, PeerID, Text string
	ExpiresAt                              time.Time
	ReplyTo                                ReplyTarget
	MediaRef                               *VideoRef
}

type OutboundResult struct {
	ActionID          string          `json:"action_id"`
	Outcome           string          `json:"outcome"`
	PlatformMessageID string          `json:"platform_message_id"`
	Code              string          `json:"code"`
	ReceiptJSON       json.RawMessage `json:"receipt_json"`
	Retryable         bool            `json:"retryable"`
	RetryAfterMS      int64           `json:"retry_after_ms"`
}

type VideoRef struct {
	Platform string `json:"platform"`
	BVID     string `json:"bvid"`
	AID      string `json:"aid"`
	URL      string `json:"url"`
	Page     int64  `json:"page"`
}

type VideoMetadata struct {
	AID         string `json:"aid"`
	BVID        string `json:"bvid"`
	CID         string `json:"cid"`
	Title       string `json:"title"`
	Description string `json:"description"`
	PicURL      string `json:"pic,omitempty"`
	Author      string `json:"author"`
	Visibility  string `json:"visibility"`
	Page        int64  `json:"page"`
	AuthorID    string `json:"author_id"`
	DurationMS  int64  `json:"duration_ms"`
}

type Outline struct {
	Title       string `json:"title"`
	Timestamp   int64  `json:"timestamp"`
	PartOutline []struct {
		Timestamp int64  `json:"timestamp"`
		Content   string `json:"content"`
	} `json:"part_outline"`
}

type SubtitleLine struct {
	From    float64 `json:"from"`
	To      float64 `json:"to"`
	Content string  `json:"content"`
}

type Comment struct {
	Author           string   `json:"author,omitempty"`
	Pictures         []string `json:"pictures,omitempty"`
	ID               string   `json:"id"`
	Text             string   `json:"text"`
	Scope            string   `json:"scope"`
	Likes            int64    `json:"likes"`
	SummaryCandidate bool     `json:"summary_candidate"`
}

type DanmakuCluster struct {
	Text       string `json:"text"`
	ProgressMS int64  `json:"progress_ms"`
	Count      int    `json:"count"`
}

type StageReport struct {
	Stage     string `json:"stage"`
	Status    string `json:"status"`
	Code      string `json:"code"`
	Truncated bool   `json:"truncated"`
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

type HotComment struct {
	Text  string `json:"text"`
	Likes int64  `json:"likes"`
}
type BrowseItem struct {
	PicURL      string           `json:"pic_url,omitempty"`
	HotComments []HotComment     `json:"-"`
	Images      []string         `json:"-"`
	AID         string           `json:"aid,omitempty"`
	AuthorID    string           `json:"author_id,omitempty"`
	Category    string           `json:"tname,omitempty"`
	Reason      string           `json:"rcmd_reason,omitempty"`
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
	Feed    string
	Limit   int
	Cursor  string
	Options json.RawMessage
}

type BrowseResult struct {
	HasMore    bool         `json:"has_more,omitempty"`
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
	State         string          `json:"state"`
	Auth          string          `json:"auth"`
	Baseline      string          `json:"baseline"`
	Circuits      []CircuitStatus `json:"circuits"`
	PendingEvents int64           `json:"pending_events"`
	LastPollAt    *time.Time      `json:"last_poll_at"`
}

type PlatformAlert struct {
	SourceID, Platform, AccountID, Scope, Previous, Current, Reason, PeerID string
	Until                                                                   *time.Time
	Revision                                                                int64
}
