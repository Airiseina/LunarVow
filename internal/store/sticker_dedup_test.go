package store

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

type dedupRow struct {
	found bool
	id    int64
	state string
}

func (r dedupRow) Scan(dest ...any) error {
	if len(dest) == 1 {
		*dest[0].(*bool) = r.found
	} else {
		*dest[0].(*int64) = r.id
		*dest[1].(*string) = r.state
	}
	return nil
}

type dedupQuery struct {
	query string
	args  []any
	row   dedupRow
}

func (q *dedupQuery) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	q.query = query
	q.args = args
	return q.row
}

type dedupBlobs struct{}

func (dedupBlobs) Backend() string             { return "seaweedfs" }
func (dedupBlobs) NapCatURL(key string) string { return "http://filer:8888" + key }
func (dedupBlobs) Put(_ context.Context, sha, ext string, _ []byte, _ string) (string, error) {
	return "/buckets/lunarvow/stickers/" + sha + "." + ext, nil
}
func (dedupBlobs) Get(context.Context, string) ([]byte, error) { return nil, nil }
func (dedupBlobs) Delete(context.Context, string) error        { return nil }

func TestStickerDedupUsesContentSHAWithSeaweedFS(t *testing.T) {
	raw := []byte("same image from different QQ file ids")
	blob, err := putSticker(t.Context(), dedupBlobs{}, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer blob.release()
	if blob.pgSHA != "" || blob.sha != stickerSHA(raw) || !strings.Contains(blob.key, blob.sha) {
		t.Fatal(blob)
	}
	q := &dedupQuery{row: dedupRow{found: true}}
	if found, err := stickerContentExists(t.Context(), q, "source", blob.sha); err != nil || !found || q.args[1] != blob.sha || strings.Contains(q.query, "blob_sha") {
		t.Fatal(found, err, q.query)
	}
	if found, err := stickerOriginKnown(t.Context(), q, "source", "qqimg:original"); err != nil || !found || q.args[1] != "qqimg:original" || !strings.Contains(q.query, "origin_asset_key") {
		t.Fatal(found, err, q.query)
	}
}

func TestStickerPerMessageAndDailyLimits(t *testing.T) {
	segments := []qq.Segment{{Type: "text", Data: map[string]string{"text": "hi"}}}
	for _, id := range []string{"1", "1", "2", "3", "4"} {
		segments = append(segments, qq.Segment{Type: "face", Data: map[string]string{"id": id}})
	}
	candidates := stickerCandidates(segments, 3)
	if len(candidates) != 3 || candidates[2].key != "face:3" {
		t.Fatal(candidates)
	}
	for _, tc := range []struct {
		manual, duplicate bool
		count, limit      int
		want              bool
	}{{false, false, 19, 20, true}, {false, false, 20, 20, false}, {true, false, 200, 20, true}, {true, true, 0, 20, false}, {false, true, 0, 20, false}} {
		if stickerAdmissionAllowed(tc.manual, tc.duplicate, tc.count, tc.limit) != tc.want {
			t.Fatal(tc)
		}
	}
	for _, c := range []StickerConfig{{DailyAutoLimit: 0, MaxPerMessage: 3}, {DailyAutoLimit: 201, MaxPerMessage: 3}, {DailyAutoLimit: 20, MaxPerMessage: 0}, {DailyAutoLimit: 20, MaxPerMessage: 11}} {
		if err := (Library{}).SetStickerConfig(t.Context(), c); err == nil {
			t.Fatal("invalid limits accepted", c)
		}
	}
}

func TestExistingLocalBriefingReturnsDuplicate(t *testing.T) {
	q := &dedupQuery{row: dedupRow{id: 42, state: "sending"}}
	r, found, err := existingBriefing(t.Context(), q, "source", "daily-key")
	if err != nil || !found || !r.Duplicate || r.RunID != 42 || r.State != "sending" || q.args[0] != "source" || q.args[1] != "daily-key" {
		t.Fatal(r, found, err)
	}
}
