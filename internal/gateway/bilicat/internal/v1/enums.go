package v1

type Cap string

const (
	CapIMReceive      Cap = "im.receive"
	CapDMText         Cap = "dm.text"
	CapDMVideo        Cap = "dm.video"
	CapDMVideoNative  Cap = "dm.video.native"
	CapVideoPopular   Cap = "video.popular"
	CapVideoRecommend Cap = "video.recommend"
	CapVideoInspect   Cap = "video.inspect"
	CapVideoComments  Cap = "video.comments"
	CapVideoDanmaku   Cap = "video.danmaku"
	CapRelation       Cap = "relation"
	CapDMVerify       Cap = "dm.verify"
	CapDMDelivery     Cap = "dm.delivery"
	CapAdminReset     Cap = "admin.reset"
)

type Bucket string

const (
	BucketAuth           Bucket = "auth"
	BucketDMRead         Bucket = "dm.read"
	BucketDMWrite        Bucket = "dm.write"
	BucketRelation       Bucket = "relation"
	BucketVideoView      Bucket = "video.view"
	BucketVideoRecommend Bucket = "video.recommend"
	BucketVideoPopular   Bucket = "video.popular"
	BucketConclusion     Bucket = "conclusion"
	BucketSubtitle       Bucket = "subtitle"
	BucketComment        Bucket = "comment"
	BucketDanmaku        Bucket = "danmaku"
	BucketDynamicWrite   Bucket = "dynamic.write"
)

type ErrorCode string

const (
	ErrInvalid        ErrorCode = "INVALID"
	ErrUnsupported    ErrorCode = "UNSUPPORTED"
	ErrVersion        ErrorCode = "VERSION"
	ErrConflict       ErrorCode = "CONFLICT"
	ErrUnauthorized   ErrorCode = "UNAUTHORIZED"
	ErrForbidden      ErrorCode = "FORBIDDEN"
	ErrIdentity       ErrorCode = "IDENTITY"
	ErrExpired        ErrorCode = "EXPIRED"
	ErrNotFound       ErrorCode = "NOT_FOUND"
	ErrBusy           ErrorCode = "BUSY"
	ErrOffline        ErrorCode = "OFFLINE"
	ErrTimeout        ErrorCode = "TIMEOUT"
	ErrUpstream       ErrorCode = "UPSTREAM"
	ErrStorage        ErrorCode = "STORAGE"
	ErrProtocol       ErrorCode = "PROTOCOL"
	ErrAuth           ErrorCode = "AUTH"
	ErrCSRF           ErrorCode = "CSRF"
	ErrRateLimit      ErrorCode = "RATE_LIMIT"
	ErrCircuitOpen    ErrorCode = "CIRCUIT_OPEN"
	ErrRisk           ErrorCode = "RISK"
	ErrNonMutualLimit ErrorCode = "NON_MUTUAL_LIMIT"
	ErrPeerDenied     ErrorCode = "PEER_DENIED"
	ErrReplied        ErrorCode = "REPLIED"
	ErrSuperseded     ErrorCode = "SUPERSEDED"
	ErrVerifyUnknown  ErrorCode = "VERIFY_UNKNOWN"
	ErrRejected       ErrorCode = "REJECTED"
	ErrInProgress     ErrorCode = "IN_PROGRESS"
	ErrUnconfirmed    ErrorCode = "UNCONFIRMED"
)

type ContentKind string

const (
	ContentText        ContentKind = "text"
	ContentImage       ContentKind = "image"
	ContentVideo       ContentKind = "video"
	ContentShare       ContentKind = "share"
	ContentUnsupported ContentKind = "unsupported"
)

type Eligibility string

const (
	Eligible   Eligibility = "eligible"
	Ambiguous  Eligibility = "ambiguous"
	Ineligible Eligibility = "ineligible"
)

type AckDisposition string

const (
	AckStored    AckDisposition = "stored"
	AckDuplicate AckDisposition = "duplicate"
	AckFiltered  AckDisposition = "filtered"
	AckClosed    AckDisposition = "closed"
)

type NackCode string

const (
	NackBusy       NackCode = "busy"
	NackStorage    NackCode = "storage"
	NackInvalid    NackCode = "invalid"
	NackVersion    NackCode = "version"
	NackMismatch   NackCode = "mismatch"
	NackOutOfOrder NackCode = "out_of_order"
)

type ReplyDecision string

const (
	ReplyAllow      ReplyDecision = "allow"
	ReplyReplied    ReplyDecision = "replied"
	ReplySuperseded ReplyDecision = "superseded"
	ReplyRevoked    ReplyDecision = "revoked"
	ReplyUnknown    ReplyDecision = "unknown"
)

type DeliveryState string

const (
	DeliveryConfirmed   DeliveryState = "confirmed"
	DeliveryNotSent     DeliveryState = "not_sent"
	DeliveryInProgress  DeliveryState = "in_progress"
	DeliveryUnconfirmed DeliveryState = "unconfirmed"
	DeliveryNotFound    DeliveryState = "not_found"
)

// Stage and StageStatus use the stage names and degradation states in §3.3.
type Stage string

const (
	StageView     Stage = "view"
	StageOfficial Stage = "official"
	StageSubtitle Stage = "subtitle"
	StageComments Stage = "comments"
	StageDanmaku  Stage = "danmaku"
)

type StageStatus string

const (
	StageOK      StageStatus = "ok"
	StageAbsent  StageStatus = "absent"
	StagePending StageStatus = "pending"
	StageTimeout StageStatus = "timeout"
	StageBlocked StageStatus = "blocked"
	StageFailed  StageStatus = "failed"
	StageSkipped StageStatus = "skipped"
)

type Action string

const (
	GetSelfInfo           Action = "get_self_info"
	GetHealth             Action = "get_health"
	GetRelation           Action = "get_relation"
	VerifyDMReplied       Action = "verify_dm_replied"
	GetDelivery           Action = "get_delivery"
	ListPopularVideos     Action = "list_popular_videos"
	ListRecommendedVideos Action = "list_recommended_videos"
	InspectVideo          Action = "inspect_video"
	GetVideoComments      Action = "get_video_comments"
	GetVideoDanmaku       Action = "get_video_danmaku"
	SendDMText            Action = "send_dm_text"
	SendDMVideo           Action = "send_dm_video"
	ResetCircuit          Action = "reset_circuit"
)
