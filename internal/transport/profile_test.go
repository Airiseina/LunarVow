package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/profile"
	"lunarvow/internal/worker/search"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProfileWriteEndpointRequiresGrantedCapability(t *testing.T) {
	for _, caps := range [][]string{nil, {"push_forward"}, {"life_feed"}} {
		r := gin.New()
		api := r.Group("/api/plugins/v1", func(c *gin.Context) { c.Set("granted_capabilities", caps) })
		registerProfilePluginAPI(api, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/plugins/v1/profile-actions", strings.NewReader(`{"action":"set_self_longnick","params":{"longNick":"你好"}}`)))
		if w.Code != 403 {
			t.Fatal(caps, w.Code, w.Body.String())
		}
	}
}

type profileAdminFixture struct {
	profileAdminRepository
	cfg      profile.Config
	breakers []profile.Breaker
	queued   int
	uploaded []byte
}

func (f *profileAdminFixture) ProfileConfig(context.Context) (profile.Config, error) {
	return f.cfg, nil
}
func (f *profileAdminFixture) ProfileBreakers(context.Context) ([]profile.Breaker, error) {
	return f.breakers, nil
}
func (f *profileAdminFixture) TestProfile(context.Context, profile.Request) (int64, error) {
	f.queued++
	return 42, nil
}
func (f *profileAdminFixture) ProfileAssets(context.Context) ([]store.ProfileAsset, error) {
	return []store.ProfileAsset{{ID: 7}}, nil
}
func (f *profileAdminFixture) ProfileAssetImage(context.Context, int64) ([]byte, error) {
	return []byte("GIF89a-original-animation"), nil
}

func (f *profileAdminFixture) AddProfileAsset(_ context.Context, data []byte) (int64, error) {
	f.uploaded = append([]byte(nil), data...)
	return 7, nil
}

func TestProfileAssetUploadChecksImageHeader(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		status     int
	}{
		{"jpeg", "\xff\xd8\xfffixture", 200},
		{"png", "\x89PNG\r\n\x1a\nfixture", 200},
		{"gif", "GIF89a-original-animation", 200},
		{"webp", "RIFF\x20\x00\x00\x00WEBPVP8 fixture", 200},
		{"html", "<!DOCTYPE html><script>alert(1)</script>", 400},
		{"svg", `<svg xmlns="http://www.w3.org/2000/svg"></svg>`, 400},
		{"empty", "", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &profileAdminFixture{}
			r := gin.New()
			registerProfileRoutes(r.Group("/api/admin"), func(*gin.Context) profileAdminRepository { return f }, nil)
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			file, err := form.CreateFormFile("file", "candidate.jpg")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = file.Write([]byte(tc.data))
			_ = form.Close()
			req := httptest.NewRequest("POST", "/api/admin/profile/assets", &body)
			req.Header.Set("Content-Type", form.FormDataContentType())
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatal(w.Code, w.Body.String())
			}
			if tc.status == 200 && string(f.uploaded) != tc.data {
				t.Fatal("image bytes changed")
			}
			if tc.status == 400 && (f.uploaded != nil || !strings.Contains(w.Body.String(), "仅支持 JPG、PNG、GIF 或 WebP 图片")) {
				t.Fatal(f.uploaded, w.Body.String())
			}
		})
	}
}
func TestProfileTestChecksSavedSwitchAndWakesItsModule(t *testing.T) {
	f := &profileAdminFixture{}
	r := gin.New()
	module := ""
	registerProfileRoutes(r.Group("/api/admin"), func(*gin.Context) profileAdminRepository { return f }, func(m string) { module = m })
	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/profile/test", strings.NewReader(`{"action":"send_qzone_msg","params":{"content":"测试"}}`)))
		return w
	}
	if w := call(); w.Code != 400 || !strings.Contains(w.Body.String(), "请先开启并保存") {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.queued != 0 || module != "" {
		t.Fatal("disabled work queued")
	}
	f.cfg.PostEnabled = true
	if w := call(); w.Code != 202 || f.queued != 1 || module != "qzone" {
		t.Fatal(w.Code, f.queued, module)
	}
	f.breakers = []profile.Breaker{{Module: "qzone", State: "open"}}
	if w := call(); w.Code != 400 || f.queued != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestProfileAssetListAndImageRequireAdminAuthentication(t *testing.T) {
	r := gin.New()
	auth := newAdminAuth("admin", "password")
	auth.routes(r)
	registerProfileRoutes(r.Group("/api/admin", auth.protect), func(*gin.Context) profileAdminRepository { return &profileAdminFixture{} }, nil)
	for _, path := range []string{"/api/admin/profile/assets", "/api/admin/profile/assets/7/image"} {
		for _, authorized := range []bool{false, true} {
			req := httptest.NewRequest("GET", path, nil)
			if authorized {
				req.SetBasicAuth("admin", "password")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if !authorized {
				if w.Code != 401 {
					t.Fatal(w.Code)
				}
				continue
			}
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if strings.HasSuffix(path, "/image") {
				if w.Header().Get("Content-Type") != "image/gif" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Body.String() != "GIF89a-original-animation" {
					t.Fatal(w.Header(), w.Body.String())
				}
			} else {
				var body struct {
					Assets []store.ProfileAsset `json:"assets"`
				}
				if json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Assets) != 1 || body.Assets[0].ID != 7 {
					t.Fatal(w.Body.String())
				}
			}
		}
	}
}
func TestManualSurfRequiresSearchAndQueuesWithoutDatabaseWork(t *testing.T) {
	wakes := 0
	r := gin.New()
	registerSchedules(r.Group("/api/admin"), &store.Relations{}, Options{WakeSurf: func() { wakes++ }, Search: &search.Fallback{Brave: &search.Brave{}}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/schedules/surf-now", strings.NewReader(`{}`)))
	if w.Code != 202 || wakes != 1 {
		t.Fatal(w.Code, w.Body.String(), wakes)
	}
	r = gin.New()
	registerSchedules(r.Group("/api/admin"), &store.Relations{}, Options{WakeSurf: func() { t.Fatal("unconfigured surf woke") }})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/schedules/surf-now", nil))
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}

func (f *profileAdminFixture) ProfileActions(context.Context) ([]profile.Action, error) {
	return []profile.Action{}, nil
}
func (f *profileAdminFixture) RecentQzoneFeeds(context.Context) ([]store.SeenQzoneFeed, error) {
	return []store.SeenQzoneFeed{{Target: "60", TID: "post", Content: "通关了", Abstime: 1800000000}}, nil
}
func TestProfileReadIncludesSeenPublicFeeds(t *testing.T) {
	f := &profileAdminFixture{}
	r := gin.New()
	registerProfileRoutes(r.Group("/api/admin"), func(*gin.Context) profileAdminRepository { return f }, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/profile", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"recent_feeds"`) || !strings.Contains(w.Body.String(), `"abstime":1800000000`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
