// Package retriever provides bounded hybrid recall after the caller has established the audience.
package retriever

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
)

type Encoder interface {
	Space() string
	Embed(context.Context, []string) ([][]float32, error)
}
type Reranker interface {
	Rank(context.Context, string, []string, int) ([]int, error)
}
type Endpoint struct {
	URL   string `json:"url"`
	Model string `json:"model"`
}
type Remote struct {
	Endpoint
	Client *http.Client
	Key    string
}

var ErrProvider = errors.New("memory provider unavailable or returned invalid data")

func (r Remote) Space() string {
	sum := sha256.Sum256([]byte(r.URL + "\n" + r.Model))
	return hex.EncodeToString(sum[:])
}
func (r Remote) post(ctx context.Context, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(b))
	if err != nil {
		return ErrProvider
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Key != "" {
		req.Header.Set("Authorization", "Bearer "+r.Key)
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return ErrProvider
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrProvider
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, out) != nil {
		return ErrProvider
	}
	return nil
}
func (r Remote) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 || len(texts) > 32 {
		return nil, ErrProvider
	}
	var reply struct {
		Data []struct {
			Index     *int
			Embedding []float32
		}
	}
	err := r.post(ctx, map[string]any{"model": r.Model, "input": texts}, &reply)
	if err != nil || len(reply.Data) != len(texts) {
		return nil, ErrProvider
	}
	out := make([][]float32, len(texts))
	dim := len(reply.Data[0].Embedding)
	for _, item := range reply.Data {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(out) || out[*item.Index] != nil || len(item.Embedding) != dim || !ValidVector(item.Embedding) {
			return nil, ErrProvider
		}
		out[*item.Index] = item.Embedding
	}
	return out, nil
}
func ValidVector(v []float32) bool {
	if len(v) == 0 || len(v) > 4096 {
		return false
	}
	var n float64
	for _, x := range v {
		a := float64(x)
		n += a * a
	}
	return n > 0 && !math.IsNaN(n) && !math.IsInf(n, 0)
}
func (r Remote) Rank(ctx context.Context, query string, docs []string, k int) ([]int, error) {
	if k < 1 || k > len(docs) || len(docs) > 32 {
		return nil, ErrProvider
	}
	var reply struct{ Results []struct{ Index *int } }
	err := r.post(ctx, map[string]any{"model": r.Model, "query": query, "documents": docs, "top_n": k}, &reply)
	if err != nil || len(reply.Results) != k {
		return nil, ErrProvider
	}
	seen := make(map[int]bool, k)
	out := make([]int, 0, k)
	for _, v := range reply.Results {
		if v.Index == nil || *v.Index < 0 || *v.Index >= len(docs) || seen[*v.Index] {
			return nil, ErrProvider
		}
		seen[*v.Index] = true
		out = append(out, *v.Index)
	}
	return out, nil
}
