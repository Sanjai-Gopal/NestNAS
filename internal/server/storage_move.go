package server

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
	"github.com/Saransh-Jainbu/nestnas/internal/vault"
)

// Moving the storage location: an admin picks a new folder (another drive, for example) and
// NestNAS copies everything there, checks the copy, and switches over. While it runs, file
// requests are paused with a clear message. Only NestNAS's own entries are copied (the users
// folder, the identity marker and the encryption key file), never unrelated files that happen to
// live in the same folder. The old copy is kept unless the admin asks to delete it.

const storageMovingMsg = "Your storage is being moved to a new location. Please wait a moment."

type moveStatus struct {
	Running   bool   `json:"running"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	Done      int64  `json:"done"`
	Total     int64  `json:"total"`
	Err       string `json:"error,omitempty"`
	Finished  bool   `json:"finished,omitempty"`
	OldKept   bool   `json:"old_kept,omitempty"`
	Linked    int    `json:"linked,omitempty"`
	StartedAt int64  `json:"started_at,omitempty"`
}

type storageMove struct {
	mu sync.Mutex
	st moveStatus
}

func (m *storageMove) snapshot() moveStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st
}

func (s *Server) isMoving() bool { return atomic.LoadInt32(&s.moving) == 1 }

// ownedEntries are the parts of a storage folder that belong to NestNAS.
func ownedEntries() []string { return []string{"users", markerName, vault.KeyFile} }

func (s *Server) storageInfo(w http.ResponseWriter, r *http.Request, u config.User) {
	p := s.st.StoragePath()
	free, _ := diskFree(p)
	total, _ := diskTotal(p)
	var used int64
	if s.storageOK() {
		used = dirSize(filepath.Join(p, "users"))
	}
	jsonOut(w, 200, map[string]interface{}{"path": p, "free": free, "total": total, "used": used, "move": s.smove.snapshot()})
}

func (s *Server) storageBrowse(w http.ResponseWriter, r *http.Request, u config.User) {
	browseListing(w, r)
}

func (s *Server) storageMkdir(w http.ResponseWriter, r *http.Request, u config.User) {
	if r.Method != http.MethodPost {
		jerr(w, 405, "POST only")
		return
	}
	browseMkdirIn(w, r)
}

// checkTarget validates a new storage location and says how much needs to be copied.
func (s *Server) checkTarget(to string) (string, int64, error) {
	from := filepath.Clean(s.st.StoragePath())
	if !filepath.IsAbs(to) {
		return "", 0, errors.New("choose a full folder path")
	}
	to = filepath.Clean(to)
	sep := string(filepath.Separator)
	if to == from || strings.HasPrefix(to+sep, from+sep) || strings.HasPrefix(from+sep, to+sep) {
		return "", 0, errors.New("choose a folder that is not inside the current storage folder (or the other way round)")
	}
	if fi, err := os.Stat(to); err == nil {
		if !fi.IsDir() {
			return "", 0, errors.New("that is a file, not a folder")
		}
		for _, e := range ownedEntries() {
			if _, err := os.Lstat(filepath.Join(to, e)); err == nil {
				return "", 0, errors.New("that folder already holds NestNAS data; choose an empty folder")
			}
		}
	} else if pfi, err := os.Stat(filepath.Dir(to)); err != nil || !pfi.IsDir() {
		return "", 0, errors.New("the folder above it doesn't exist")
	}
	need := dirSize(filepath.Join(from, "users"))
	if free, ok := diskFree(existingParent(to)); ok && free < uint64(need)+uint64(config.GB/10) {
		return "", 0, errors.New("there isn't enough free space there")
	}
	return to, need, nil
}

func existingParent(p string) string {
	for {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		q := filepath.Dir(p)
		if q == p {
			return p
		}
		p = q
	}
}

func (s *Server) storageMoveStart(w http.ResponseWriter, r *http.Request, u config.User) {
	var d struct {
		Path      string `json:"path"`
		DeleteOld bool   `json:"delete_old"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	if !s.storageOK() {
		jerr(w, 503, storageGoneMsg)
		return
	}
	if atomicBusy(&s.convRunning) {
		jerr(w, 409, "Wait until the encryption conversion has finished")
		return
	}
	to, need, err := s.checkTarget(d.Path)
	if err != nil {
		jerr(w, 400, err.Error())
		return
	}
	if !atomic.CompareAndSwapInt32(&s.moving, 0, 1) {
		jerr(w, 409, "The storage is already being moved")
		return
	}
	from := filepath.Clean(s.st.StoragePath())
	s.smove.mu.Lock()
	s.smove.st.Running, s.smove.st.From, s.smove.st.To, s.smove.st.Done, s.smove.st.Total = true, from, to, 0, need
	s.smove.st.Err, s.smove.st.Finished, s.smove.st.OldKept, s.smove.st.Linked, s.smove.st.StartedAt = "", false, !d.DeleteOld, 0, time.Now().Unix()
	s.smove.mu.Unlock()
	go s.runStorageMove(from, to, d.DeleteOld)
	jsonOut(w, 200, map[string]interface{}{"ok": true, "bytes": need})
}

func (s *Server) runStorageMove(from, to string, deleteOld bool) {
	fail := func(err error) {
		log.Printf("storage move to %s failed: %v", to, err)
		s.smove.mu.Lock()
		s.smove.st.Running, s.smove.st.Err = false, err.Error()
		s.smove.mu.Unlock()
		atomic.StoreInt32(&s.moving, 0)
	}
	// let uploads that were already running finish
	for i := 0; atomic.LoadInt32(&s.activeWrites) > 0; i++ {
		if i > 600 {
			fail(errors.New("files were still being uploaded; try again when uploads have finished"))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	snapMu.Lock()
	defer snapMu.Unlock()
	created := false
	if _, err := os.Stat(to); os.IsNotExist(err) {
		if err := os.Mkdir(to, 0o755); err != nil {
			fail(errors.New("can't create the new folder"))
			return
		}
		created = true
	}
	cleanup := func() {
		if created {
			os.RemoveAll(to)
		} else {
			for _, e := range ownedEntries() {
				os.RemoveAll(filepath.Join(to, e))
			}
		}
	}
	links := map[[2]uint64]string{}
	var files int
	var bytes int64
	for _, e := range ownedEntries() {
		src := filepath.Join(from, e)
		if _, err := os.Lstat(src); err != nil {
			continue
		}
		if err := s.copyTree(src, filepath.Join(to, e), links, &files, &bytes); err != nil {
			cleanup()
			fail(errors.New("copying failed: " + err.Error()))
			return
		}
	}
	// check the copy before switching over
	vf, vb := countTree(filepath.Join(to, "users"))
	sf, sb := countTree(filepath.Join(from, "users"))
	if vf != sf || vb != sb {
		cleanup()
		fail(errors.New("the copy did not match the original, so nothing was changed"))
		return
	}
	sub, best := "", -1
	for _, p := range placesFn() {
		rel, err := filepath.Rel(p.Path, to)
		if err == nil && !strings.HasPrefix(rel, "..") && len(p.Path) > best {
			sub, best = rel, len(p.Path)
		}
	}
	if err := s.st.SetStoragePath(to); err != nil {
		cleanup()
		fail(errors.New("couldn't save the new location"))
		return
	}
	_ = s.st.SetStorageIdentity(s.st.StorageID(), sub)
	s.mu.Lock()
	s.okPath, s.usage = "", map[string]usageEntry{}
	s.mu.Unlock()
	if deleteOld {
		for _, e := range ownedEntries() {
			os.RemoveAll(filepath.Join(from, e))
		}
	}
	log.Printf("storage moved from %s to %s (%d files)", from, to, files)
	s.smove.mu.Lock()
	s.smove.st.Running, s.smove.st.Finished, s.smove.st.Done = false, true, s.smove.st.Total
	s.smove.mu.Unlock()
	atomic.StoreInt32(&s.moving, 0)
	s.kickIndexer()
}

// copyTree copies a file or folder, keeping permissions, dates and (where the drive allows it)
// hard links, so snapshots don't double in size.
func (s *Server) copyTree(src, dst string, links map[[2]uint64]string, files *int, bytes *int64) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if err := os.Mkdir(target, fi.Mode().Perm()|0o700); err != nil && !os.IsExist(err) {
				return err
			}
			return nil
		case !fi.Mode().IsRegular():
			return nil // symlinks and devices are never part of a user's files
		}
		*files++
		if k, ok := fileKey(fi); ok {
			if first, seen := links[k]; seen && os.Link(first, target) == nil {
				s.smove.mu.Lock()
				s.smove.st.Linked++
				s.smove.mu.Unlock()
				return nil
			}
			links[k] = target
		}
		if err := copyFile(p, target, fi); err != nil {
			return err
		}
		*bytes += fi.Size()
		s.smove.mu.Lock()
		s.smove.st.Done += fi.Size()
		s.smove.mu.Unlock()
		return nil
	})
}

func copyFile(src, dst string, fi os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, time.Now(), fi.ModTime())
}

// countTree counts regular files and their bytes.
func countTree(root string) (int, int64) {
	var n int
	var b int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n++
				b += fi.Size()
			}
		}
		return nil
	})
	return n, b
}
