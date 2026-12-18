package v1

type ReplyTarget struct {
	PeerID     ID  `json:"peer_id"`
	MsgKey     ID  `json:"msg_key"`
	Seq        Seq `json:"seq"`
	OccurredAt UTC `json:"occurred_at"`
}
type InspectTarget struct {
	PeerID     ID   `json:"peer_id"`
	MsgKey     ID   `json:"msg_key"`
	Seq        Seq  `json:"seq"`
	OccurredAt *UTC `json:"occurred_at"`
}

// Optional selector pointers preserve presence; the codec requires exactly one.
type VideoRef struct {
	BVID *string `json:"bvid,omitempty"`
	AID  *ID     `json:"aid,omitempty"`
	URL  *string `json:"url,omitempty"`
	Page *int64  `json:"page,omitempty" min:"1"`
}
type SendVideoRef struct {
	AID  *ID     `json:"aid,omitempty"`
	BVID *string `json:"bvid,omitempty"`
}
type ReplyCheck struct {
	Decision        ReplyDecision `json:"decision"`
	CheckedAt       UTC           `json:"checked_at"`
	EvidenceTop     *Seq          `json:"evidence_top"`
	ThroughSeq      *Seq          `json:"through_seq"`
	LaterSelfKey    *ID           `json:"later_self_key"`
	LatestRealInSeq *Seq          `json:"latest_real_in_seq"`
	Reason          string        `json:"reason" enum:"complete,later_self,newer_peer,target_missing,identity,gap,read_failed,revoked,ambiguous"`
}
type Receipt struct {
	ActionID    UUID   `json:"action_id"`
	PeerID      ID     `json:"peer_id"`
	MsgKey      ID     `json:"msg_key"`
	MsgType     int64  `json:"msg_type" enum:"1,7"`
	Format      string `json:"format" enum:"text,video_card"`
	Evidence    string `json:"evidence" const:"platform_ack"`
	ConfirmedAt UTC    `json:"confirmed_at"`
}
type Delivery interface{ isDelivery() }
type ConfirmedDelivery struct {
	State   DeliveryState `json:"state" const:"confirmed"`
	Receipt Receipt       `json:"receipt"`
}

func (ConfirmedDelivery) isDelivery() {}

type NotSentDelivery struct {
	State        DeliveryState `json:"state" const:"not_sent"`
	Code         ErrorCode     `json:"code"`
	PlatformCode NullableInt64 `json:"platform_code,omitzero"`
	Retryable    bool          `json:"retryable"`
}

func (NotSentDelivery) isDelivery() {}

type UnresolvedDelivery struct {
	State   DeliveryState `json:"state" enum:"in_progress,unconfirmed,not_found"`
	Receipt Null          `json:"receipt"`
}

func (UnresolvedDelivery) isDelivery() {}

type ReadParams interface{ isReadParams() }
type WriteParams interface{ isWriteParams() }
type AdminParams interface{ isAdminParams() }
type GetSelfInfoParams struct{}

func (GetSelfInfoParams) isReadParams() {}

type GetHealthParams struct{}

func (GetHealthParams) isReadParams() {}

type GetRelationParams struct {
	PeerID ID `json:"peer_id"`
}

func (GetRelationParams) isReadParams() {}

type VerifyDMRepliedParams struct {
	Target InspectTarget `json:"target"`
}

func (VerifyDMRepliedParams) isReadParams() {}

type GetDeliveryParams struct {
	ActionID       UUID   `json:"action_id"`
	IdempotencyKey string `json:"idempotency_key"`
}

func (GetDeliveryParams) isReadParams() {}

type InspectVideoParams struct {
	Video     VideoRef `json:"video"`
	Mode      *string  `json:"mode,omitempty" enum:"auto,full"`
	Include   []string `json:"include,omitzero" items_enum:"official,subtitle,comments,danmaku"`
	Languages []string `json:"languages,omitzero"`
	MaxBytes  *int64   `json:"max_bytes,omitempty"`
}

func (InspectVideoParams) isReadParams() {}

type GetVideoCommentsParams struct {
	AID         ID      `json:"aid"`
	Root        *ID     `json:"root,omitempty"`
	Cursor      *string `json:"cursor,omitempty"`
	Limit       *int64  `json:"limit,omitempty"`
	ExpandRoots *int64  `json:"expand_roots,omitempty"`
}

func (GetVideoCommentsParams) isReadParams() {}

type GetVideoDanmakuParams struct {
	AID      ID      `json:"aid"`
	CID      ID      `json:"cid"`
	Segments []int64 `json:"segments,omitzero"`
	Limit    *int64  `json:"limit,omitempty"`
}

func (GetVideoDanmakuParams) isReadParams() {}

type SendDMTextParams struct {
	AllowReplied bool        `json:"allow_replied,omitempty"`
	ReplyTo      ReplyTarget `json:"reply_to"`
	Text         string      `json:"text"`
}

func (SendDMTextParams) isWriteParams() {}

type SendDMVideoParams struct {
	Note         string       `json:"note,omitempty"`
	AllowReplied bool         `json:"allow_replied,omitempty"`
	ReplyTo      ReplyTarget  `json:"reply_to"`
	Video        SendVideoRef `json:"video"`
}

func (SendDMVideoParams) isWriteParams() {}

type ResetCircuitParams struct {
	Bucket           Bucket `json:"bucket"`
	ExpectedRevision int64  `json:"expected_revision" min:"0"`
}

func (ResetCircuitParams) isAdminParams() {}

type ReadActionRequest[P ReadParams] struct {
	Echo      string `json:"echo"`
	Action    Action `json:"action"`
	TimeoutMS int64  `json:"timeout_ms"`
	Params    P      `json:"params"`
}
type AdminActionRequest[P AdminParams] struct {
	Echo      string `json:"echo"`
	Action    Action `json:"action"`
	TimeoutMS int64  `json:"timeout_ms"`
	Params    P      `json:"params"`
}
type WriteActionRequest[P WriteParams] struct {
	Echo           string `json:"echo"`
	Action         Action `json:"action"`
	TimeoutMS      int64  `json:"timeout_ms"`
	ActionID       UUID   `json:"action_id"`
	IdempotencyKey string `json:"idempotency_key"`
	ExpiresAt      UTC    `json:"expires_at"`
	Params         P      `json:"params"`
}

// R is intentionally generic: §6.2 does not freeze every read result shape.
// The decoder concretizes Health, ReplyCheck and Delivery, and retains
// json.RawMessage for the remaining R values. Their contents are still checked
// recursively for duplicate keys, UTF-8 and trailing data.
type ReadOrAdminResponse[R any] struct {
	Echo   string `json:"echo"`
	Action Action `json:"action"`
	Status string `json:"status" const:"ok"`
	Result R      `json:"result"`
}
type ReadOrAdminFailure struct {
	Echo         string        `json:"echo"`
	Action       Action        `json:"action"`
	Status       string        `json:"status" const:"failed"`
	Code         ErrorCode     `json:"code"`
	PlatformCode NullableInt64 `json:"platform_code,omitzero"`
	Retryable    bool          `json:"retryable"`
	RetryAfterMS *int64        `json:"retry_after_ms" min:"0"`
	Message      *string       `json:"message,omitempty"`
}
type WriteActionResponse struct {
	Echo     string  `json:"echo"`
	Action   Action  `json:"action"`
	ActionID UUID    `json:"action_id"`
	Status   string  `json:"status" const:"ok"`
	Outcome  string  `json:"outcome" const:"confirmed"`
	Result   Receipt `json:"result"`
}
type WriteActionFailure struct {
	Echo         string        `json:"echo"`
	Action       Action        `json:"action"`
	ActionID     UUID          `json:"action_id"`
	Status       string        `json:"status" const:"failed"`
	Outcome      string        `json:"outcome" const:"not_sent"`
	Code         ErrorCode     `json:"code"`
	PlatformCode NullableInt64 `json:"platform_code,omitzero"`
	Retryable    bool          `json:"retryable"`
	RetryAfterMS *int64        `json:"retry_after_ms" min:"0"`
	Message      *string       `json:"message,omitempty"`
}
type WriteActionUnknown struct {
	Echo         string    `json:"echo"`
	Action       Action    `json:"action"`
	ActionID     UUID      `json:"action_id"`
	Status       string    `json:"status" const:"unconfirmed"`
	Outcome      string    `json:"outcome" const:"unknown"`
	Code         ErrorCode `json:"code" enum:"IN_PROGRESS,UNCONFIRMED"`
	Retryable    bool      `json:"retryable" const:"false"`
	RetryAfterMS *int64    `json:"retry_after_ms" min:"0"`
	Message      *string   `json:"message,omitempty"`
}

type ListPopularVideosParams struct {
	Page  int64 `json:"page"`
	Limit int64 `json:"limit"`
}

func (ListPopularVideosParams) isReadParams() {}

type ListRecommendedVideosParams struct {
	Limit int64 `json:"limit"`
}

func (ListRecommendedVideosParams) isReadParams() {}
