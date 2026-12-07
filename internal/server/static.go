package server

import (
	"net/http"
	"strings"

	"github.com/Saransh-Jainbu/nestnas/internal/web"
)

// Public static files: the self-hosted fonts and the app icons and manifest that let a phone
// install the dashboard ("Add to Home Screen").

// fonts serves the embedded typefaces at /fonts/<name>.woff2 (public, immutable, read-only).
func (s *Server) fonts() http.Handler {
	fs := http.StripPrefix("/fonts/", http.FileServer(http.FS(web.Fonts())))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ".woff2") || r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		fs.ServeHTTP(w, r)
	})
}

// Public, static assets that let a phone install the dashboard as an app ("Add to Home Screen").

func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(`{"name":"NestNAS","short_name":"NestNAS","description":"Your own private cloud storage","start_url":"/","scope":"/","display":"standalone","background_color":"#05080c","theme_color":"#05080c","icons":[{"src":"/icon.png","sizes":"256x256","type":"image/png","purpose":"any"},{"src":"/icon-512.png","sizes":"512x512","type":"image/png","purpose":"any"}]}`))
}

func (s *Server) icon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(web.Icon)
}

func (s *Server) icon512(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(web.Icon512)
}

func (s *Server) favicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(web.Favicon)
}

// mark serves the round logo mark (white on transparent) used inside the dashboard.
func (s *Server) mark(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(web.Mark)
}
