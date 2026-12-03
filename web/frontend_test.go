package web_test

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"lunarvow/web"
)

func TestFrontendServesAllBuiltAssets(t *testing.T) {
	// Read the build directory, not the embedded FS: the latter would hide the
	// missing underscore assets from this regression test with the old pattern.
	files := os.DirFS("dist")
	if _, err := fs.Stat(files, "assets"); os.IsNotExist(err) {
		t.Skip("Go-only checkout; build web/admin to verify bundled assets")
	} else if err != nil {
		t.Fatal(err)
	}
	handler := web.Frontend()
	err := fs.WalkDir(files, "assets", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		t.Run(path, func(t *testing.T) {
			want, err := fs.ReadFile(files, path)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/"+path, nil))
			if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), want) {
				t.Fatalf("asset %s: status %d or incorrect content", path, response.Code)
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
