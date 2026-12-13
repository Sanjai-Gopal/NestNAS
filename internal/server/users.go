package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
)

// ---------- user accounts (admins only) ----------

type userView struct {
	Name  string `json:"name"`
	Admin bool   `json:"admin"`
	Quota int64  `json:"quota"`
	Used  int64  `json:"used"`
}

func (s *Server) users(w http.ResponseWriter, r *http.Request, _ config.User) {
	out := []userView{}
	for _, u := range s.st.Users() {
		root, _ := s.userRoot(u.Name)
		out = append(out, userView{u.Name, u.Admin, u.QuotaBytes, s.usedBytes(u.Name, root, false)})
	}
	jsonOut(w, 200, map[string]interface{}{"users": out})
}

func (s *Server) addUser(w http.ResponseWriter, r *http.Request, _ config.User) {
	var d struct {
		Name     string  `json:"name"`
		Password string  `json:"password"`
		QuotaGB  float64 `json:"quota_gb"`
		Admin    bool    `json:"admin"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	d.Name = strings.ToLower(strings.TrimSpace(d.Name))
	switch err := s.st.AddUser(d.Name, d.Password, int64(d.QuotaGB*float64(config.GB)), d.Admin); err {
	case nil:
		_, _ = s.userRoot(d.Name)
		jsonOut(w, 200, map[string]bool{"ok": true})
	case config.ErrExists:
		jerr(w, 409, "That username is taken")
	default:
		jerr(w, 400, "Username: a-z 0-9 _ - (max 32). Password: 8+ chars. Size: more than 0 GB.")
	}
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, me config.User) {
	var d struct {
		Name       string `json:"name"`
		DeleteData bool   `json:"delete_data"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	if d.Name == me.Name {
		jerr(w, 400, "You can't delete yourself")
		return
	}
	if err := s.st.DeleteUser(d.Name); err != nil {
		jerr(w, 400, "Can't delete that user")
		return
	}
	s.clearDavCache()
	s.forgetWatch(d.Name)
	s.stopStreams(func(viewer string, _ *stream) bool { return strings.HasPrefix(viewer, d.Name+"|") })
	s.mu.Lock()
	for k, v := range s.sessions {
		if v.user == d.Name {
			delete(s.sessions, k)
		}
	}
	s.mu.Unlock()
	if d.DeleteData && config.ValidName(d.Name) {
		_ = os.RemoveAll(filepath.Join(s.st.StoragePath(), "users", d.Name))
	}
	jsonOut(w, 200, map[string]bool{"ok": true})
}

func (s *Server) setQuota(w http.ResponseWriter, r *http.Request, _ config.User) {
	var d struct {
		Name    string  `json:"name"`
		QuotaGB float64 `json:"quota_gb"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	if err := s.st.SetQuota(d.Name, int64(d.QuotaGB*float64(config.GB))); err != nil {
		jerr(w, 400, "Invalid size or user")
		return
	}
	jsonOut(w, 200, map[string]bool{"ok": true})
}
