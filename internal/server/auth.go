package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/auth"
	"github.com/Saransh-Jainbu/nestnas/internal/config"
	"github.com/Saransh-Jainbu/nestnas/internal/vault"
	"github.com/Saransh-Jainbu/nestnas/internal/web"
)

// ---------- sessions ----------

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, user string, extra map[string]interface{}) {
	tok := auth.Token(32)
	s.mu.Lock()
	for k, v := range s.sessions { // opportunistic cleanup
		if time.Now().After(v.expires) {
			delete(s.sessions, k)
		}
	}
	s.sessions[tok] = session{user, time.Now().Add(sessionTTL)}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: int(sessionTTL.Seconds())})
	out := map[string]interface{}{"ok": true}
	for k, v := range extra {
		out[k] = v
	}
	jsonOut(w, 200, out)
}

func (s *Server) currentUser(r *http.Request) (config.User, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return config.User{}, false
	}
	s.mu.Lock()
	sess, ok := s.sessions[c.Value]
	if ok && time.Now().After(sess.expires) {
		delete(s.sessions, c.Value)
		ok = false
	}
	s.mu.Unlock()
	if !ok {
		return config.User{}, false
	}
	return s.st.User(sess.user) // fails if the user was deleted
}

type userHandler func(w http.ResponseWriter, r *http.Request, u config.User)

func (s *Server) authed(h userHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.currentUser(r)
		if !ok {
			jerr(w, 401, "login required")
			return
		}
		s.noteClient(r, u.Name)
		if s.isMoving() && !storageExempt(r.URL.Path) {
			jerr(w, 503, storageMovingMsg)
			return
		}
		if !s.storageOK() && !storageExempt(r.URL.Path) {
			jerr(w, 503, storageGoneMsg)
			return
		}
		if !lockExempt(r.URL.Path) && s.locked() {
			jerr(w, http.StatusLocked, lockedMsg)
			return
		}
		h(w, r, u)
	}
}

func (s *Server) adminOnly(h userHandler) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u config.User) {
		if !u.Admin {
			jerr(w, 403, "admins only")
			return
		}
		h(w, r, u)
	})
}

func (s *Server) tooManyFails(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := s.fails[ip][:0]
	for _, t := range s.fails[ip] {
		if time.Since(t) < 10*time.Minute {
			recent = append(recent, t)
		}
	}
	s.fails[ip] = recent
	return len(recent) >= 8
}

// ---------- pages & auth endpoints ----------

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
	_, _ = w.Write(web.Index)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	_, logged := s.currentUser(r)
	jsonOut(w, 200, map[string]interface{}{"setup_needed": !s.st.Configured(), "logged_in": logged, "version": s.Version,
		"storage_ok": !s.st.Configured() || s.storageOK(), "moving": s.isMoving(),
		"encrypted": s.encrypted(), "locked": s.st.Configured() && s.storageOK() && s.locked(), "tls": s.TLSPort > 0})
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jerr(w, 405, "POST only")
		return
	}
	if s.st.Configured() {
		jerr(w, 409, "already set up")
		return
	}
	var d struct {
		Username    string  `json:"username"`
		Password    string  `json:"password"`
		StoragePath string  `json:"storage_path"`
		QuotaGB     float64 `json:"quota_gb"`
		Encrypt     bool    `json:"encrypt"`
		Passphrase  string  `json:"passphrase"`
		AutoUnlock  bool    `json:"auto_unlock"`
	}
	if !readJSON(w, r, &d) {
		return
	}
	d.Username = strings.ToLower(strings.TrimSpace(d.Username))
	if !config.ValidName(d.Username) {
		jerr(w, 400, "Username: 1-32 chars, a-z 0-9 _ -")
		return
	}
	if len(d.Password) < 8 {
		jerr(w, 400, "Password must be at least 8 characters")
		return
	}
	if d.QuotaGB <= 0 {
		jerr(w, 400, "Size must be greater than 0")
		return
	}
	if d.Encrypt {
		if len(d.Passphrase) < 12 {
			jerr(w, 400, "Encryption passphrase must be at least 12 characters (a few random words work well)")
			return
		}
		if d.Passphrase == d.Password {
			jerr(w, 400, "Use a different passphrase for encryption than your login password")
			return
		}
	}
	storage := strings.TrimSpace(d.StoragePath)
	if storage == "" {
		home, _ := os.UserHomeDir()
		storage = filepath.Join(home, "NestNAS-Storage")
	} else if strings.HasPrefix(storage, "~/") {
		home, _ := os.UserHomeDir()
		storage = filepath.Join(home, storage[2:])
	}
	storage, err := filepath.Abs(storage)
	if err == nil {
		err = os.MkdirAll(filepath.Join(storage, "users"), 0o755)
	}
	if err != nil {
		jerr(w, 400, "Can't create storage folder: "+err.Error())
		return
	}
	recovery := ""
	if d.Encrypt {
		rec, err := s.vault.Init(storage, d.Passphrase)
		if errors.Is(err, vault.ErrExists) {
			jerr(w, 409, "That folder already holds encrypted NestNAS data. Choose a new, empty folder.")
			return
		} else if err != nil {
			jerr(w, 500, "couldn't set up encryption")
			return
		}
		recovery = rec
	}
	if err := s.st.Setup(d.Username, d.Password, storage, int64(d.QuotaGB*float64(config.GB))); err != nil {
		if d.Encrypt {
			s.vault.Lock()
			os.Remove(filepath.Join(storage, vault.KeyFile))
		}
		jerr(w, 500, "setup failed")
		return
	}
	var extra map[string]interface{}
	if d.Encrypt {
		_ = s.st.SetEncryption(true, d.AutoUnlock)
		if d.AutoUnlock {
			_ = s.writeAutoKey()
		}
		extra = map[string]interface{}{"recovery_key": recovery}
	}
	s.initStorageIdentity(storage)
	s.startSession(w, r, d.Username, extra)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jerr(w, 405, "POST only")
		return
	}
	ip := clientIP(r)
	if s.tooManyFails(ip) {
		jerr(w, 429, "Too many attempts. Try again in a few minutes.")
		return
	}
	var d struct{ Username, Password string }
	if !readJSON(w, r, &d) {
		return
	}
	u, ok := s.st.Authenticate(strings.ToLower(strings.TrimSpace(d.Username)), d.Password)
	if !ok {
		s.mu.Lock()
		s.fails[ip] = append(s.fails[ip], time.Now())
		s.mu.Unlock()
		time.Sleep(time.Second)
		jerr(w, 401, "Wrong username or password")
		return
	}
	s.startSession(w, r, u.Name, nil)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1})
	jsonOut(w, 200, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, u config.User) {
	root, err := s.userRoot(u.Name)
	if errors.Is(err, errNoStorage) { // drive unplugged: you can still sign in and see why nothing works
		jsonOut(w, 200, map[string]interface{}{"name": u.Name, "admin": u.Admin, "quota": u.QuotaBytes, "used": 0, "storage_ok": false})
		return
	}
	if err != nil {
		jerr(w, 500, "storage error")
		return
	}
	jsonOut(w, 200, map[string]interface{}{
		"name": u.Name, "admin": u.Admin, "quota": u.QuotaBytes, "used": s.usedBytes(u.Name, root, false),
	})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u config.User) {
	var d struct{ Old, New string }
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	if _, ok := s.st.Authenticate(u.Name, d.Old); !ok {
		jerr(w, 403, "Current password is wrong")
		return
	}
	if err := s.st.SetPassword(u.Name, d.New); err != nil {
		jerr(w, 400, "New password must be at least 8 characters")
		return
	}
	s.clearDavCache()
	jsonOut(w, 200, map[string]bool{"ok": true})
}
