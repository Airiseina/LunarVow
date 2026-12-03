package web

import (
	"embed"
	"io/fs"
	"net/http"
)

// dist includes a small committed shell so a Go-only checkout compiles. Docker
// and npm builds replace it with the Vue application before compiling the bot.
//
//go:embed all:dist
var frontend embed.FS

func Frontend() http.Handler {
	files, _ := fs.Sub(frontend, "dist")
	server := http.FileServer(http.FS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			body, err := fs.ReadFile(files, "app.html")
			if err != nil {
				body, _ = fs.ReadFile(files, "index.html")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(body)
			return
		}
		server.ServeHTTP(w, r)
	})
}
