package server

import (
	"net/http"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
	"github.com/Saransh-Jainbu/nestnas/internal/qr"
)

// qrCode draws a QR code (SVG) for an address, so a phone can scan it instead of typing it.
// The picture is generated entirely here (no user text is placed in the SVG), but it is still
// served with a sandboxing policy like every other inline file.
func (s *Server) qrCode(w http.ResponseWriter, r *http.Request, u config.User) {
	text := r.URL.Query().Get("text")
	if text == "" || len(text) > 200 {
		jerr(w, 400, "nothing to encode")
		return
	}
	c, err := qr.Encode(text)
	if err != nil {
		jerr(w, 400, "too long for a QR code")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write([]byte(c.SVG()))
}
