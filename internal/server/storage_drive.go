package server

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/auth"
)

// ---------- the storage drive: is it plugged in, is it the right one, where did it move ----------

var errNoStorage = errors.New("storage drive not connected")

const markerName = ".nestnas-id"

// placesFn lists mounted drives; a variable so tests can simulate re-plugging a drive.
var placesFn = listPlaces

// storageOK reports whether the storage drive is present AND is the right one. An unplugged
// external drive leaves an empty mount point on the internal disk, and without this check
// NestNAS would quietly fill the laptop's disk (or serve a different drive's files). If the
// drive was mounted somewhere else this time, it is found again by its identity marker.
func (s *Server) storageOK() bool {
	if s.isMoving() {
		return false // paused while the storage moves; never go looking for it meanwhile
	}
	if s.driveHere(s.st.StoragePath()) {
		return true
	}
	s.mu.Lock() // not here: look for the drive at a new mount point, at most every 2s
	recent := time.Since(s.relocAt) < 2*time.Second
	if !recent {
		s.relocAt = time.Now()
	}
	s.mu.Unlock()
	if recent || !s.tryRelocate() {
		return false
	}
	return s.driveHere(s.st.StoragePath())
}

// driveHere checks, freshly on every call, that the storage folder exists (so an unplug is
// noticed immediately), and that it carries our identity marker (cached for 2s).
func (s *Server) driveHere(p string) bool {
	if fi, err := os.Stat(filepath.Join(p, "users")); err != nil || !fi.IsDir() {
		return false
	}
	id := s.st.StorageID()
	if id == "" { // storage from an older version: adopt it by stamping an identity now
		s.initStorageIdentity(p)
		return true
	}
	s.mu.Lock()
	cached := s.okPath == p && time.Since(s.okAt) < 2*time.Second
	s.mu.Unlock()
	if cached {
		return true
	}
	b, err := os.ReadFile(filepath.Join(p, markerName))
	if err != nil || strings.TrimSpace(string(b)) != id {
		return false
	}
	s.mu.Lock()
	s.okPath, s.okAt = p, time.Now()
	s.mu.Unlock()
	return true
}

// tryRelocate looks for our drive at a new mount point (same folder inside the drive, same marker).
func (s *Server) tryRelocate() bool {
	id, sub := s.st.StorageID(), s.st.StorageSub()
	if id == "" || sub == "" {
		return false
	}
	for _, p := range placesFn() {
		cand := filepath.Join(p.Path, sub)
		if b, err := os.ReadFile(filepath.Join(cand, markerName)); err == nil && strings.TrimSpace(string(b)) == id {
			if err := s.st.SetStoragePath(cand); err != nil {
				return false
			}
			s.mu.Lock()
			s.usage = map[string]usageEntry{}
			s.mu.Unlock()
			log.Printf("storage drive found again at %s", cand)
			return true
		}
	}
	return false
}

// initStorageIdentity stamps the storage folder with a random id and remembers where it sits
// inside its drive, so it can be recognised after the drive is unplugged and plugged back in.
func (s *Server) initStorageIdentity(storage string) {
	s.idMu.Lock()
	defer s.idMu.Unlock()
	if s.st.StorageID() != "" {
		return // already stamped (e.g. by a concurrent request)
	}
	id := auth.Token(16)
	if os.WriteFile(filepath.Join(storage, markerName), []byte(id+"\n"), 0o644) != nil {
		return
	}
	sub, best := "", -1
	for _, p := range placesFn() {
		rel, err := filepath.Rel(p.Path, storage)
		if err == nil && !strings.HasPrefix(rel, "..") && len(p.Path) > best {
			sub, best = rel, len(p.Path)
		}
	}
	_ = s.st.SetStorageIdentity(id, sub)
}

const storageGoneMsg = "Your storage drive isn't connected. Plug it back in and try again."

func (s *Server) userRoot(name string) (string, error) {
	if !s.storageOK() {
		return "", errNoStorage
	}
	root := filepath.Join(s.st.StoragePath(), "users", name)
	// Mkdir, never MkdirAll: if the drive vanished a moment ago this must fail rather than
	// recreate the storage folders on the internal disk.
	if err := os.Mkdir(root, 0o755); err != nil && !os.IsExist(err) {
		if os.IsNotExist(err) {
			return "", errNoStorage
		}
		return "", err
	}
	return root, nil
}

func (s *Server) usedBytes(user string, root string, fresh bool) int64 {
	s.mu.Lock()
	e, ok := s.usage[user]
	s.mu.Unlock()
	if ok && !fresh && time.Since(e.at) < 15*time.Second {
		return e.bytes
	}
	n := dirSize(root)
	s.mu.Lock()
	s.usage[user] = usageEntry{n, time.Now()}
	s.mu.Unlock()
	return n
}

func (s *Server) invalidate(user string) {
	s.mu.Lock()
	delete(s.usage, user)
	s.mu.Unlock()
}
