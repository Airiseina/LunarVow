package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// The vendored otlptracehttp v1.29 rebuilds URLs from Host and Path, losing
// RawQuery. Keep the standard otlptrace exporter and implement its HTTP wire client.
type httpClient struct {
	client   *http.Client
	endpoint string
	headers  map[string]string
}

func newHTTPClient(endpoint *url.URL, headers map[string]string) *httpClient {
	if endpoint.Path == "" || endpoint.Path == "/" {
		endpoint.Path = "/v1/traces"
	}
	return &httpClient{endpoint: endpoint.String(), headers: headers, client: &http.Client{
		Timeout: exportTimeout, Transport: http.DefaultTransport.(*http.Transport).Clone(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}
func (*httpClient) Start(context.Context) error  { return nil }
func (c *httpClient) Stop(context.Context) error { c.client.CloseIdleConnections(); return nil }

type collectorError int

func (e collectorError) Error() string { return fmt.Sprintf("HTTP %d", e) }

func (c *httpClient) UploadTraces(ctx context.Context, spans []*tracepb.ResourceSpans) error {
	data, err := proto.Marshal(&collector.ExportTraceServiceRequest{ResourceSpans: spans})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return collectorError(res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	contentType := strings.ToLower(res.Header.Get("Content-Type"))
	var rejected int64
	switch {
	case strings.Contains(contentType, "protobuf"):
		var reply collector.ExportTraceServiceResponse
		if err = proto.Unmarshal(body, &reply); err != nil {
			return err
		}
		rejected = reply.GetPartialSuccess().GetRejectedSpans()
	case strings.Contains(contentType, "application/json"):
		var reply struct {
			PartialSuccess struct{ RejectedSpans json.Number }
		}
		if json.Unmarshal(body, &reply) == nil {
			rejected, _ = reply.PartialSuccess.RejectedSpans.Int64()
		}
	}
	if rejected > 0 {
		return fmt.Errorf("OTLP rejected %d spans", rejected)
	}
	return nil
}
