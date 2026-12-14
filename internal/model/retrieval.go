package model

import (
	"context"
	"errors"
	"fmt"
	"time"
)

func (g *Gateway) probeRetrieval(ctx context.Context, t Target, role string) (ProbeResult, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := ProbeResult{Role: role, Target: t, State: "ok", Message: "连接正常"}
	var err error
	if g.Retrieval == nil {
		err = Failure{Code: "disabled"}
	} else {
		remote, e := g.Retrieval(ctx, role, t)
		err = e
		if err == nil {
			remote.Provider = t.Provider
			out.Target.Model = remote.Model
			if role == "embedding" {
				vectors, e := remote.Embed(ctx, []string{"连通性测试"})
				err = e
				if err == nil {
					out.Dimension = len(vectors[0])
					out.Message = fmt.Sprintf("连接正常（%d 维）", out.Dimension)
				}
			} else {
				_, err = remote.Rank(ctx, "测试", []string{"这是一条测试文档", "无关内容"}, 1)
			}
		}
	}
	if err != nil {
		out.State = Code(err)
		reason := err.Error()
		var failure Failure
		if errors.As(err, &failure) {
			switch failure.Code {
			case "disabled":
				reason = "未启用检索模型"
			case "provider_unavailable":
				reason = "服务商未配置或已停用"
			case "invalid_endpoint":
				reason = "模型接口地址无效"
			}
		}
		out.Message = "连接失败：" + reason
	}
	out.At, out.DurationMS = time.Now(), time.Since(started).Milliseconds()
	return out, err
}
