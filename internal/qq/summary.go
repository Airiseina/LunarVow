package qq

import "time"

// Summary is safe for the authenticated status API: no message body or tokens.
type Summary struct {
	States       map[string]int64   `json:"outbox_states"`
	Recent       []DeliveryStatus   `json:"recent_deliveries"`
	OpenGaps     int64              `json:"open_history_gaps"`
	UnfilledGaps int64              `json:"unfilled_history_gaps"`
	Media        []MediaObservation `json:"media_observations"`
}
type DeliveryStatus struct {
	ActionID  string    `json:"action_id"`
	State     string    `json:"state"`
	Code      string    `json:"code"`
	ReceiptID string    `json:"receipt_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
type MediaObservation struct {
	Type         string   `json:"type"`
	Fields       []string `json:"fields"`
	Count        int64    `json:"count"`
	SendVerified bool     `json:"send_verified"`
}
