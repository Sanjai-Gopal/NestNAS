package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
)

type moveFail struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// moveItems moves files and folders into another folder of the same user. A name that is
// already taken there gets a number added ("photo (2).jpg"), so nothing is overwritten.
// Share links and file versions follow the move.
func (s *Server) moveItems(w http.ResponseWriter, r *http.Request, u config.User) {
	var d struct {
		Paths []string `json:"paths"`
		To    string   `json:"to"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	if len(d.Paths) == 0 || len(d.Paths) > 5000 {
		jerr(w, 400, "choose between 1 and 5000 items")
		return
	}
	root, dest, err := s.resolve(u, d.To)
	if err != nil {
		jerr(w, 400, "bad destination")
		return
	}
	if fi, err := os.Stat(dest); err != nil || !fi.IsDir() {
		jerr(w, 404, "that folder doesn't exist")
		return
	}
	sep := string(filepath.Separator)
	moved, skipped := 0, 0
	renamed := []string{}
	failed := []moveFail{}
	for _, p := range d.Paths {
		_, abs, err := s.resolve(u, p)
		if err != nil || abs == root {
			failed = append(failed, moveFail{p, "can't move that"})
			continue
		}
		if _, err := os.Lstat(abs); err != nil {
			failed = append(failed, moveFail{p, "not found"})
			continue
		}
		if filepath.Dir(abs) == dest {
			skipped++ // already there
			continue
		}
		if abs == dest || strings.HasPrefix(dest+sep, abs+sep) {
			failed = append(failed, moveFail{p, "a folder can't be moved into itself"})
			continue
		}
		target := filepath.Join(dest, filepath.Base(abs))
		if reserved(root, target) {
			failed = append(failed, moveFail{p, reservedNameMsg})
			continue
		}
		if _, err := os.Lstat(target); err == nil {
			target = uniqueName(target)
			renamed = append(renamed, filepath.Base(target))
		}
		oldRel, newRel := relOf(root, abs), relOf(root, target)
		if err := os.Rename(abs, target); err != nil {
			failed = append(failed, moveFail{p, "move failed"})
			continue
		}
		s.moveVersionHistory(root, oldRel, newRel, target)
		_ = s.st.MoveSharePaths(u.Name, oldRel, newRel)
		s.moveWatch(u.Name, oldRel, newRel)
		moved++
	}
	s.invalidate(u.Name)
	jsonOut(w, 200, map[string]interface{}{"moved": moved, "skipped": skipped, "renamed": renamed, "failed": failed})
}

// moveVersionHistory carries the kept versions of a moved file (or of every file in a moved folder).
func (s *Server) moveVersionHistory(root, oldRel, newRel, target string) {
	if _, err := os.Stat(filepath.Join(root, versionsName)); err != nil {
		return
	}
	follow := func(o, n string) {
		from, to := versionDir(root, o), versionDir(root, n)
		if _, err := os.Stat(from); err == nil {
			if _, err := os.Stat(to); os.IsNotExist(err) {
				_ = os.Rename(from, to)
			}
		}
	}
	fi, err := os.Stat(target)
	if err != nil {
		return
	}
	if !fi.IsDir() {
		follow(oldRel, newRel)
		return
	}
	_ = filepath.WalkDir(target, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n := relOf(root, p)
			follow(oldRel+strings.TrimPrefix(n, newRel), n)
		}
		return nil
	})
}
