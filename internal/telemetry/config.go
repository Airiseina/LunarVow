// Package telemetry projects local OTel spans and optionally exports them via OTLP.
package telemetry

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"golang.org/x/net/http/httpguts"
)

type Config struct {
	OTLPEndpoint   string  `json:"otlp_endpoint"`
	OTLPProtocol   string  `json:"otlp_protocol"`
	OTLPHeaders    Headers `json:"otlp_headers"`
	ServiceName    string  `json:"service_name"`
	ServiceVersion string  `json:"service_version"`
}

// Headers accepts a JSON object or the same key=value list used in the environment.
type Headers map[string]string

func (h *Headers) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var raw string
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		headers, err := ParseHeaders(raw)
		*h = headers
		return err
	}
	return json.Unmarshal(data, (*map[string]string)(h))
}

func (c Config) Validate() error {
	if c.OTLPProtocol != "" && c.OTLPProtocol != "http" && c.OTLPProtocol != "grpc" {
		return errors.New("telemetry.otlp_protocol must be http or grpc")
	}
	if c.OTLPEndpoint != "" {
		u, err := url.Parse(c.OTLPEndpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("telemetry.otlp_endpoint requires an HTTP(S) URL without embedded credentials")
		}
	}
	for k, v := range c.OTLPHeaders {
		if !httpguts.ValidHeaderFieldName(k) || !httpguts.ValidHeaderFieldValue(v) {
			return errors.New("invalid telemetry.otlp_headers")
		}
	}
	return nil
}

func ParseHeaders(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	headers := make(map[string]string)
	for pair := range strings.SplitSeq(raw, ",") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, errors.New("telemetry.otlp_headers requires comma-separated key=value pairs")
		}
		headers[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return headers, nil
}
