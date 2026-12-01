package napcat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
)

// Only resolve a file received in the current turn. Never read NapCat/local filesystem paths.
func (c *Client) TextFile(ctx context.Context, m qq.Message, segment qq.Segment) (string, error) {
	name := strings.ToLower(segment.Data["name"])
	if !strings.HasSuffix(name, ".txt") && !strings.HasSuffix(name, ".md") && !strings.HasSuffix(name, ".markdown") {
		return "", errors.New("暂只支持 TXT 或 Markdown 文件")
	}
	if size, _ := strconv.ParseInt(segment.Data["size"], 10, 64); size > memory.MaxArtifactBytes {
		return "", errors.New("文件超过 256 KiB")
	}
	id := segment.Data["file_id"]
	if id == "" {
		id = segment.Data["id"]
	}
	if id == "" {
		return "", errors.New("缺少 QQ 文件标识")
	}
	action := "get_private_file_url"
	params := map[string]any{"user_id": m.Actor, "file_id": id}
	if m.Kind == "group" {
		action = "get_group_file_url"
		params = map[string]any{"group_id": m.Group, "file_id": id}
	}
	response, _, err := c.Send(ctx, action, params, "")
	if err != nil || !response.OK() {
		return "", errors.New("QQ 文件下载地址不可用")
	}
	var info struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(response.Data, &info) != nil {
		return "", errors.New("QQ 文件地址格式错误")
	}
	return downloadTextFile(ctx, info.URL)
}

func downloadTextFile(ctx context.Context, endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("QQ 文件地址无效")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
				return nil, errors.New("QQ 文件地址不是公开下载地址")
			}
		}
		dialer := net.Dialer{}
		for _, ip := range ips {
			if conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
				return conn, nil
			}
		}
		return nil, errors.New("QQ 文件服务器不可达")
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.New("QQ 文件请求无效")
	}
	response, err := client.Do(req)
	if err != nil {
		return "", errors.New("QQ 文件读取失败或超时")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.ContentLength > memory.MaxArtifactBytes {
		return "", errors.New("QQ 文件不可用或超过 256 KiB")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, memory.MaxArtifactBytes+1))
	if err != nil || len(raw) > memory.MaxArtifactBytes || !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0) {
		return "", errors.New("文件不是有效 UTF-8 文本或超过 256 KiB")
	}
	return strings.TrimPrefix(string(raw), "\ufeff"), nil
}
