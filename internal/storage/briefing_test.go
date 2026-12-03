package storage

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBriefingNamespaceKeepsStickerPrefix(t *testing.T) {
	var requested string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = r.URL.Path
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(201)
	}))
	defer server.Close()
	original := SeaweedFSBlobStore{FilerURL: server.URL, Prefix: "/buckets/lunarvow/stickers", NapCatBase: "http://seaweedfs:8888"}
	blobs := BriefingStore(original)
	key, err := blobs.Put(t.Context(), strings.Repeat("a", 64), "gif", []byte("image"), "image/gif")
	if err != nil || !strings.HasPrefix(requested, "/buckets/lunarvow/briefing/") || requested != key || blobs.NapCatURL(key) != "http://seaweedfs:8888"+key || original.Prefix != "/buckets/lunarvow/stickers" {
		t.Fatal(requested, key, err)
	}
}
