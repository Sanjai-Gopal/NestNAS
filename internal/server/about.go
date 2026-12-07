package server

import (
	"context"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
	"github.com/Saransh-Jainbu/nestnas/internal/update"
)

// ---------- About NestNAS, and updating it (Settings tab) ----------

type updater struct {
	mu         sync.Mutex
	exe        string // program file to replace; "" = self-update not offered (e.g. desktop app)
	restart    func() // restarts the program after an update
	last       update.Release
	lastAt     time.Time
	installing bool
}

// EnableSelfUpdate lets admins install a new release from Settings. exe is the running
// program's file and restart starts the new one.
func (s *Server) EnableSelfUpdate(exe string, restart func()) {
	s.upd.mu.Lock()
	s.upd.exe, s.upd.restart = exe, restart
	s.upd.mu.Unlock()
}

// about is shown to everyone: the version and where to find the project.
func (s *Server) about(w http.ResponseWriter, r *http.Request, u config.User) {
	jsonOut(w, 200, map[string]interface{}{
		"version":  s.Version,
		"release":  update.IsRelease(s.Version),
		"platform": runtime.GOOS + "/" + runtime.GOARCH,
		"repo":     update.RepoURL,
		"releases": update.ReleasesURL,
		"issues":   update.IssuesURL,
		"website":  update.WebsiteURL,
		"license":  "MIT",
	})
}

// updateCheck asks GitHub for the newest release (only when an admin presses the button;
// remembered for 10 minutes so repeated presses don't hit GitHub's limits).
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request, u config.User) {
	s.upd.mu.Lock()
	rel, at, exe, restart := s.upd.last, s.upd.lastAt, s.upd.exe, s.upd.restart
	s.upd.mu.Unlock()
	if rel.Version == "" || time.Since(at) > 10*time.Minute || r.URL.Query().Get("fresh") == "1" {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		var err error
		if rel, err = update.Latest(ctx); err != nil {
			jerr(w, 502, err.Error())
			return
		}
		s.upd.mu.Lock()
		s.upd.last, s.upd.lastAt = rel, time.Now()
		s.upd.mu.Unlock()
	}
	newer := update.Newer(rel.Version, s.Version)
	can, why := false, ""
	switch {
	case !update.IsRelease(s.Version):
		why = "This is a development build, so it isn't updated automatically. Build the new version from the source code, or install a release."
	case exe == "" || restart == nil:
		why = "This copy of NestNAS (for example the desktop app) is updated by installing the new version from GitHub."
	case update.ThisAsset() == "" || rel.Assets[update.ThisAsset()] == "":
		why = "The new version has no download for this computer (" + runtime.GOOS + "/" + runtime.GOARCH + "). Get it from GitHub."
	default:
		can, why = update.CanReplace(exe)
	}
	jsonOut(w, 200, map[string]interface{}{
		"current": s.Version, "latest": rel.Version, "newer": newer, "notes": rel.Notes, "url": rel.URL,
		"published": rel.Published.Unix(), "can_install": newer && can, "reason": why, "encrypted": s.encrypted(), "auto_unlock": s.st.AutoUnlock(),
	})
}

// updateInstall downloads the newest release for this computer, verifies its checksum, puts it in
// place of the running program and restarts. The answer is sent before the restart.
func (s *Server) updateInstall(w http.ResponseWriter, r *http.Request, u config.User) {
	if r.Method != http.MethodPost {
		jerr(w, 405, "use POST")
		return
	}
	s.upd.mu.Lock()
	exe, restart, busy := s.upd.exe, s.upd.restart, s.upd.installing
	if !busy {
		s.upd.installing = true
	}
	s.upd.mu.Unlock()
	if busy {
		jerr(w, 409, "An update is already being installed.")
		return
	}
	done := func() { s.upd.mu.Lock(); s.upd.installing = false; s.upd.mu.Unlock() }
	if exe == "" || restart == nil || !update.IsRelease(s.Version) {
		done()
		jerr(w, 400, "This copy of NestNAS can't update itself. Download the new version from GitHub.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	rel, err := update.Latest(ctx)
	if err != nil {
		done()
		jerr(w, 502, err.Error())
		return
	}
	if !update.Newer(rel.Version, s.Version) {
		done()
		jerr(w, 400, "You already have the newest version.")
		return
	}
	if err := update.Install(ctx, rel, exe); err != nil {
		done()
		jerr(w, 500, "The update wasn't installed: "+err.Error())
		return
	}
	jsonOut(w, 200, map[string]interface{}{"installed": rel.Version, "restarting": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go func() {
		time.Sleep(time.Second) // let the answer reach the browser
		restart()
	}()
}
