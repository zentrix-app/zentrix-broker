package main

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:web/dist
var webDistFS embed.FS

// RegisterWebUI mounts the embedded SPA on the mux.
func RegisterWebUI(mux *http.ServeMux) {
	sub, err := fs.Sub(webDistFS, "web/dist")
	if err != nil {
		return
	}
	fileServer := http.FileServer(http.FS(sub))

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// Do not intercept API or IDP routes
		path := r.URL.Path
		if strings.HasPrefix(path, "/sim/") ||
			strings.HasPrefix(path, "/statements") ||
			strings.HasPrefix(path, "/oauth/") ||
			strings.HasPrefix(path, "/.well-known/") ||
			path == "/health" ||
			path == "/authorize" ||
			path == "/token" ||
			path == "/jwks" {
			http.NotFound(w, r)
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		// Check if file exists in the embedded directory
		f, err := sub.Open(cleanPath)
		if err == nil {
			_ = f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}

		// Fallback to index.html for SPA client-side routing
		indexFile, err := sub.Open("index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer indexFile.Close()

		stat, err := indexFile.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}

		http.ServeContent(w, r, "index.html", stat.ModTime(), indexFile.(interface {
			Read([]byte) (int, error)
			Seek(int64, int) (int64, error)
		}))
	})
}
