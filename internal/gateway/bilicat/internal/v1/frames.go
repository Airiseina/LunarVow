package v1

// Frame is sealed to validated wire envelopes. Its data remains a concrete DTO.
type Frame interface{ isFrame() }
type WSBase struct {
	V         string `json:"v" const:"1.0"`
	SelfID    ID     `json:"self_id"`
	SessionID UUID   `json:"session_id"`
}
type HTTPBase struct {
	V         string `json:"v" const:"1.0"`
	SelfID    ID     `json:"self_id"`
	SessionID Null   `json:"session_id"`
}
type Wire[D any] struct {
	WSBase
	Type string `json:"type"`
	At   UTC    `json:"at"`
	Data D      `json:"data"`
}

func (Wire[D]) isFrame() {}

type HTTPWire[D any] struct {
	HTTPBase
	Type string `json:"type"`
	At   UTC    `json:"at"`
	Data D      `json:"data"`
}

func (HTTPWire[D]) isFrame() {}

type Circuit struct {
	Bucket   Bucket  `json:"bucket"`
	State    string  `json:"state" enum:"closed,open,half_open"`
	Reason   *string `json:"reason"`
	Until    *UTC    `json:"until"`
	Revision int64   `json:"revision" min:"0"`
}
type Health struct {
	State           string    `json:"state" enum:"ready,degraded,draining,offline"`
	Auth            string    `json:"auth" enum:"ok,missing,expired,unknown"`
	Baseline        string    `json:"baseline" enum:"new,scanning,ready,recovering"`
	LastPollAt      *UTC      `json:"last_poll_at"`
	PendingEvents   int64     `json:"pending_events" min:"0"`
	OldestPendingAt *UTC      `json:"oldest_pending_at"`
	GapCount        int64     `json:"gap_count" min:"0"`
	DiscoveryGap    bool      `json:"discovery_gap"`
	UnknownWrites   int64     `json:"unknown_writes" min:"0"`
	Circuits        []Circuit `json:"circuits"`
}
type ResumePoint struct {
	PeerID          ID     `json:"peer_id"`
	Watermark       Seq    `json:"watermark"`
	Anchor          string `json:"anchor" enum:"complete,new_segment"`
	LastBlockSeq    *Seq   `json:"last_block_seq"`
	LastConsumedSeq *Seq   `json:"last_consumed_seq"`
	PrivacyDenied   bool   `json:"privacy_denied"`
	Unresolved      bool   `json:"unresolved"`
}
type WelcomeData struct {
	HeartbeatMS   int64 `json:"heartbeat_ms" min:"0"`
	AckTimeoutMS  int64 `json:"ack_timeout_ms" min:"0"`
	MaxFrameBytes int64 `json:"max_frame_bytes" min:"0"`
	MaxUnacked    int64 `json:"max_unacked" min:"0"`
	MaxActions    int64 `json:"max_actions" min:"0"`
	Granted       []Cap `json:"granted"`
}
type LifecycleData struct {
	Phase              string `json:"phase" enum:"connected,draining,shutdown"`
	InstanceID         UUID   `json:"instance_id"`
	StoreID            UUID   `json:"store_id"`
	CheckpointRevision int64  `json:"checkpoint_revision" min:"0"`
	Version            string `json:"version"`
	Capabilities       []Cap  `json:"capabilities"`
	Health             Health `json:"health"`
}
type ReadyResumeData struct {
	Enabled            []Cap  `json:"enabled"`
	Mode               string `json:"mode" const:"resume"`
	CheckpointRevision int64  `json:"checkpoint_revision" min:"0"`
}
type ReadyBaselineData struct {
	Enabled            []Cap  `json:"enabled"`
	Mode               string `json:"mode" enum:"bootstrap,reset"`
	RestoreID          UUID   `json:"restore_id"`
	CheckpointRevision int64  `json:"checkpoint_revision" min:"0"`
	BaselineAt         UTC    `json:"baseline_at"`
}
type ReadyRestoredData struct {
	Enabled            []Cap         `json:"enabled"`
	Mode               string        `json:"mode" const:"restored"`
	RestoreID          UUID          `json:"restore_id"`
	CheckpointRevision int64         `json:"checkpoint_revision" min:"0"`
	BaselineAt         UTC           `json:"baseline_at"`
	Points             []ResumePoint `json:"points"`
}
type RestoredAckData struct {
	RestoreID          UUID  `json:"restore_id"`
	StoreID            UUID  `json:"store_id"`
	CheckpointRevision int64 `json:"checkpoint_revision" min:"0"`
}
type HeartbeatData struct {
	UptimeMS      int64  `json:"uptime_ms" min:"0"`
	State         string `json:"state" enum:"ready,degraded,draining,offline"`
	PendingEvents int64  `json:"pending_events" min:"0"`
	Unconfirmed   int64  `json:"unconfirmed" min:"0"`
	LastPollAt    *UTC   `json:"last_poll_at"`
}
type StatusData struct {
	Scope    string `json:"scope" enum:"auth,dm.read,dm.write,relation,video.view,video.recommend,video.popular,conclusion,subtitle,comment,danmaku,dynamic.write,link,storage,discovery,peer"`
	Previous string `json:"previous"`
	Current  string `json:"current"`
	Reason   string `json:"reason"`
	Until    *UTC   `json:"until"`
	PeerID   *ID    `json:"peer_id,omitempty"`
	Revision int64  `json:"revision" min:"0"`
}
type FlowData struct {
	MaxUnacked int64 `json:"max_unacked" min:"0"`
}

// ValidateMaximum enforces the negotiated upper bound, which is session state,
// rather than part of the standalone JSON contract.
func (f FlowData) ValidateMaximum(max int64) bool { return f.MaxUnacked >= 0 && f.MaxUnacked <= max }

type ReliableHead struct {
	EventID  string `json:"event_id"`
	WindowID UUID   `json:"window_id"`
	Ordinal  int64  `json:"ordinal" min:"1"`
}
type MsgHead struct {
	PeerID      ID          `json:"peer_id"`
	MsgKey      ID          `json:"msg_key"`
	Seq         Seq         `json:"seq"`
	OccurredAt  *UTC        `json:"occurred_at"`
	Mode        string      `json:"mode" enum:"poll,backfill"`
	Eligibility Eligibility `json:"eligibility"`
	MsgSource   int64       `json:"msg_source"`
}
type Content interface{ isContent() }
type TextContent struct {
	Kind ContentKind `json:"kind" const:"text"`
	Text string      `json:"text"`
}

func (TextContent) isContent() {}

type ImageItem struct {
	URL       *string  `json:"url,omitempty"`
	Width     *float64 `json:"width,omitempty"`
	Height    *float64 `json:"height,omitempty"`
	ImageType *string  `json:"image_type,omitempty"`
	Original  *bool    `json:"original,omitempty"`
	SizeKB    *float64 `json:"size_kb,omitempty"`
}
type ImageContent struct {
	Kind  ContentKind `json:"kind" const:"image"`
	Items []ImageItem `json:"items"`
}

func (ImageContent) isContent() {}

type VideoContent struct {
	Kind   ContentKind `json:"kind" const:"video"`
	Source int64       `json:"source" const:"5"`
	AID    ID          `json:"aid"`
	BVID   *string     `json:"bvid,omitempty"`
	Title  *string     `json:"title,omitempty"`
	Author *string     `json:"author,omitempty"`
	Thumb  *string     `json:"thumb,omitempty"`
}

func (VideoContent) isContent() {}

type ShareContent struct {
	Kind   ContentKind `json:"kind" const:"share"`
	Source int64       `json:"source"`
	ID     *ID         `json:"id,omitempty"`
	Title  *string     `json:"title,omitempty"`
}

func (ShareContent) isContent() {}

type UnsupportedContent struct {
	Kind   ContentKind `json:"kind" const:"unsupported"`
	Reason string      `json:"reason" enum:"unknown_type,invalid_content,unavailable,oversize,system_source"`
}

func (UnsupportedContent) isContent() {}

type IncomingData struct {
	ReliableHead
	MsgHead
	SenderID       ID      `json:"sender_id"`
	ReceiverID     ID      `json:"receiver_id"`
	MsgType        int64   `json:"msg_type"`
	Content        Content `json:"content"`
	ReadStatus     string  `json:"read_status" enum:"read,unread,unknown"`
	PlatformAckSeq *Seq    `json:"platform_ack_seq"`
}
type ObservedData struct {
	ReliableHead
	MsgHead
	MsgType int64 `json:"msg_type"`
}
type RevokedData struct {
	ReliableHead
	MsgHead
	TargetMsgKey ID `json:"target_msg_key"`
	SenderID     ID `json:"sender_id"`
}
type WindowEndData struct {
	EventID       string  `json:"event_id"`
	WindowID      UUID    `json:"window_id"`
	PeerID        ID      `json:"peer_id"`
	OldAnchor     Seq     `json:"old_anchor"`
	OldestFetched *Seq    `json:"oldest_fetched"`
	TopSeq        Seq     `json:"top_seq"`
	CoveredTo     Seq     `json:"covered_to"`
	RecordCount   int64   `json:"record_count" min:"0"`
	Coverage      string  `json:"coverage" enum:"complete,partial"`
	GapReason     *string `json:"gap_reason"`
	BaselineAt    UTC     `json:"baseline_at"`
}
type AckData struct {
	EventID         string         `json:"event_id"`
	WindowID        UUID           `json:"window_id"`
	PeerID          ID             `json:"peer_id"`
	Disposition     AckDisposition `json:"disposition"`
	ReceivedThrough int64          `json:"received_through" min:"0"`
	CommittedAt     UTC            `json:"committed_at"`
}
type NackData struct {
	EventID         string   `json:"event_id"`
	WindowID        UUID     `json:"window_id"`
	PeerID          ID       `json:"peer_id"`
	Code            NackCode `json:"code"`
	ExpectedOrdinal *int64   `json:"expected_ordinal,omitempty" min:"1"`
	ReceivedThrough *int64   `json:"received_through,omitempty" min:"0"`
	RetryAfterMS    *int64   `json:"retry_after_ms" min:"0"`
}
type Welcome = Wire[WelcomeData]
type Lifecycle = Wire[LifecycleData]
type ReadyResume = Wire[ReadyResumeData]
type ReadyBaseline = Wire[ReadyBaselineData]
type ReadyRestored = Wire[ReadyRestoredData]
type RestoredAck = Wire[RestoredAckData]
type Heartbeat = Wire[HeartbeatData]
type Status = Wire[StatusData]
type Flow = Wire[FlowData]
type Incoming = Wire[IncomingData]
type Observed = Wire[ObservedData]
type Revoked = Wire[RevokedData]
type WindowEnd = Wire[WindowEndData]
type Ack = Wire[AckData]
type Nack = Wire[NackData]
