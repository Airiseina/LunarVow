package trace

import (
	"encoding/json"
	"io"
	"strings"
)

// UpstreamError reads only a small error envelope. Never stringify a JSON
// response: gateways sometimes include the entire request alongside "error".
func UpstreamError(body io.Reader, key string, inputs ...string) (kind, message string) {
	b, readErr := io.ReadAll(io.LimitReader(body, 4096))
	if readErr != nil && len(b) == 0 {
		return "", "failed reading upstream error response"
	}
	s := strings.TrimSpace(string(b))
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
		var envelope struct {
			Error   json.RawMessage
			Message string
		}
		if json.Unmarshal(b, &envelope) != nil {
			return "", "invalid or truncated upstream error JSON"
		}
		message = envelope.Message
		var upstream struct {
			Type, Message string
			Code          json.RawMessage
		}
		if json.Unmarshal(envelope.Error, &upstream) == nil {
			kind = upstream.Type
			if kind == "" {
				if json.Unmarshal(upstream.Code, &kind) != nil {
					var n json.Number
					if json.Unmarshal(upstream.Code, &n) == nil {
						kind = n.String()
					}
				}
			}
			if upstream.Message != "" {
				message = upstream.Message
			}
		} else if len(envelope.Error) > 0 {
			_ = json.Unmarshal(envelope.Error, &message)
		}
	} else {
		message = s
	}
	return SafeDiagnostic(kind, key, 128), SafeDiagnostic(message, key, 300, inputs...)
}

// Mask exact input echoes before truncation. Do not register conversation
// contents as global secrets, which would retain them past this request.
func SafeDiagnostic(s, key string, limit int, inputs ...string) string {
	// Process authentication schemes and signed URLs before replacing possible
	// echoes that could also occur inside the scheme or query parameter name.
	s = Redact(s)
	if key != "" {
		s = strings.ReplaceAll(s, key, masked)
	}
	for _, input := range inputs {
		if input != "" {
			if strings.ContainsAny(input, "\t\n\r") {
				input = Redact(input)
			}
			s = strings.ReplaceAll(s, input, "[正文已隐藏]")
		}
	}
	return SafeText(s, limit)
}
