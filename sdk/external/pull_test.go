package external

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPullHTTPAuthDisabledBoundsAndMissingHandler(t *testing.T) {
	calls := 0
	r := Runner{BearerToken: "fixture-token", HandlePull: func(ctx context.Context, req PullRequest) (PullResponse, error) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 10*time.Minute || time.Until(deadline) < 9*time.Minute {
			t.Error("missing pull timeout")
		}
		if req.Topic == "fail" {
			return PullResponse{}, errors.New("private_fixture")
		}
		if req.Topic == "large" {
			return PullResponse{Summary: strings.Repeat("x", 1<<20)}, nil
		}
		return PullResponse{Items: []PullItem{{Title: req.Topic}}}, nil
	}}
	h := r.Handler()
	call := func(path, body, token string) int {
		q := httptest.NewRequest("POST", path, strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		if strings.Contains(w.Body.String(), "private_fixture") {
			t.Error("raw error leaked")
		}
		return w.Code
	}
	if call("/pull", `{}`, "wrong") != 401 || call("/pull", `{"topic":"AI"}`, "fixture-token") != 200 || calls != 1 {
		t.Fatal("auth or handler")
	}
	if call("/pull", `{"topic":"fail"}`, "fixture-token") != 502 || call("/pull", `{"topic":"large"}`, "fixture-token") != 502 {
		t.Fatal("response boundary")
	}
	if call("/pull", `{"topic":"`+strings.Repeat("x", 4<<20)+`"}`, "fixture-token") != 400 {
		t.Fatal("request boundary")
	}
	w := httptest.NewRecorder()
	q := httptest.NewRequest("PUT", "/config", strings.NewReader(`{"enabled":false,"config_version":1}`))
	q.Header.Set("Authorization", "Bearer fixture-token")
	h.ServeHTTP(w, q)
	if call("/pull", `{}`, "fixture-token") != 409 {
		t.Fatal("disabled")
	}
	empty := httptest.NewRecorder()
	(&Runner{}).Handler().ServeHTTP(empty, httptest.NewRequest("POST", "/pull", strings.NewReader(`{}`)))
	if empty.Code != 404 {
		t.Fatal(empty.Code)
	}
}

func TestPullReleasesRunnerLockDuringCollection(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	r := Runner{HandlePull: func(context.Context, PullRequest) (PullResponse, error) {
		close(started)
		<-release
		return PullResponse{Items: []PullItem{}}, nil
	}}
	h := r.Handler()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/pull", strings.NewReader(`{}`)))
	}()
	<-started
	configDone := make(chan struct{})
	go func() {
		defer close(configDone)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("PUT", "/config", strings.NewReader(`{"enabled":false,"config_version":2}`)))
		if w.Code != 200 {
			t.Error(w.Code)
		}
	}()
	select {
	case <-configDone:
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("pull held the config lock")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/manifest", nil))
	if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
		t.Fatal(w.Code)
	}
	close(release)
	<-done
}
