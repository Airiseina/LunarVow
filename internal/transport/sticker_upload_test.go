package transport

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
)

func TestStickerUploadsStayInMemory(t *testing.T) {
	t.Setenv("TMP", "Z:/lunarvow-nonexistent-readonly")
	t.Setenv("TEMP", "Z:/lunarvow-nonexistent-readonly")
	t.Setenv("TMPDIR", "/lunarvow-nonexistent-readonly")
	for _, api := range []bool{false, true} {
		router := gin.New()
		if api {
			registerLibraryAPI(router.Group(""), &store.Library{}, false)
		} else {
			registerStickers(router.Group(""), &store.Library{})
		}
		for _, size := range []int{store.MaxStickerBytes, store.MaxStickerBytes + 1, store.MaxStickerBytes + (64 << 10)} {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			file, err := writer.CreateFormFile("file", "animated.gif")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(file, strings.NewReader(strings.Repeat("x", size)))
			_ = writer.Close()
			req := httptest.NewRequest(http.MethodPost, "/stickers/upload", &body)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if size == store.MaxStickerBytes {
				if req.MultipartForm == nil || len(req.MultipartForm.File["file"]) != 1 {
					t.Fatal("10 MiB multipart failed to parse in readonly container", api, rec.Code, rec.Body.String())
				}
				f, err := req.MultipartForm.File["file"][0].Open()
				if err != nil {
					t.Fatal(err)
				}
				if _, disk := f.(*os.File); disk {
					t.Fatal("upload spilled to disk")
				}
				_ = f.Close()
			}
			// Legacy form checks CSRF after parsing. API reports file size errors
			// directly; both report a body-limit error before touching the DB.
			if size == store.MaxStickerBytes+(64<<10) || (api && size > store.MaxStickerBytes) {
				if rec.Code != 400 || !strings.Contains(rec.Body.String(), "10 MiB") {
					t.Fatal(api, size, rec.Code, rec.Body.String())
				}
			}
		}
	}
}
