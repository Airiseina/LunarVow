package retriever

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"lunarvow/internal/memory"
)

func TestRemoteIndexMappingAndFusion(t *testing.T) {
	response := `{"data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}]}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("request contract")
		}
		fmt.Fprint(w, response)
	}))
	defer s.Close()
	api := Remote{Endpoint: Endpoint{URL: s.URL, Model: "fixture"}, Client: s.Client(), Key: "fixture"}
	out, err := api.Embed(context.Background(), []string{"甲", "乙"})
	if err != nil || out[0][0] != 1 || out[1][1] != 1 {
		t.Fatal(out, err)
	}
	response = `{"data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[0,1]}]}`
	if _, err = api.Embed(context.Background(), []string{"甲", "乙"}); err == nil {
		t.Fatal("duplicate vectors accepted")
	}
	response = `{"results":[{"index":1},{"index":0}]}`
	idx, err := api.Rank(context.Background(), "乙", []string{"甲", "乙"}, 2)
	if err != nil || !slices.Equal(idx, []int{1, 0}) {
		t.Fatal(idx, err)
	}
	ids := Fuse(3, []int64{9, 7, 9}, []int64{7, 8})
	if !slices.Equal(ids, []int64{7, 9, 8}) {
		t.Fatal(ids)
	}
	ids = Keywords("星露谷42", []memory.Fact{{ID: 1, Body: "摄影"}, {ID: 2, Body: "星露谷版本42"}}, 2)
	if !slices.Equal(ids, []int64{2}) {
		t.Fatal(ids)
	}
}
