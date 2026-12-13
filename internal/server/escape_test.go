package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// signedIn returns a function that makes requests to s as the admin.
func signedIn(t *testing.T, s *Server) func(method, url, body string) *httptest.ResponseRecorder {
	t.Helper()
	var cookie string
	do := func(method, url, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := do("POST", "/api/login", `{"username":"admin","password":"password123"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d", w.Code)
	}
	cookie = strings.Split(w.Header().Get("Set-Cookie"), ";")[0]
	return do
}

// Nobody may create NestNAS's own folders: the server trusts what it finds in them.
func TestReservedNamesCannotBeCreated(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	do := signedIn(t, s)
	root, err := s.userRoot("admin")
	if err != nil {
		t.Fatal(err)
	}
	reserved := []string{trashName, versionsName, snapshotsName, searchName}
	// other spellings that case-insensitive drives and Windows treat as the same folder
	spellings := append([]string{".Snapshots", ".snapshots.", ".trash "}, reserved...)
	if err := os.Mkdir(filepath.Join(root, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range spellings {
		body, _ := json.Marshal(map[string]string{"path": "/x", "name": name})
		if w := do("POST", "/api/rename", string(body)); w.Code == http.StatusOK {
			t.Errorf("rename to %q was allowed", name)
			_ = os.Rename(filepath.Join(root, name), filepath.Join(root, "x"))
		}
		if w := do("PUT", "/api/upload?path=/&name="+strings.ReplaceAll(name, " ", "%20"), "data"); w.Code == http.StatusOK {
			t.Errorf("upload named %q was allowed", name)
			_ = os.Remove(filepath.Join(root, name))
		}
	}
	for _, name := range reserved {
		inner := filepath.Join(root, "x", name)
		if err := os.Mkdir(inner, 0o755); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]interface{}{"paths": []string{"/x/" + name}, "to": "/"})
		do("POST", "/api/move", string(body))
		if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
			t.Errorf("move created %q in the user's folder", name)
		}
		_ = os.RemoveAll(inner)
		_ = os.RemoveAll(filepath.Join(root, name))
	}
	// the same names are ordinary folders further down
	if w := do("POST", "/api/rename", `{"path":"/x","name":"y"}`); w.Code != http.StatusOK {
		t.Fatalf("ordinary rename: %d", w.Code)
	}
	if err := os.Mkdir(filepath.Join(root, "y", "z"), 0o755); err != nil {
		t.Fatal(err)
	}
	if w := do("POST", "/api/rename", `{"path":"/y/z","name":".trash"}`); w.Code != http.StatusOK {
		t.Errorf("a .trash folder below the top level is the user's own: %d", w.Code)
	}
}

// A manifest that names anything but a stored copy must not be read, however it got there.
func TestForgedSnapshotManifestIsRejected(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	do := signedIn(t, s)
	root, err := s.userRoot("admin")
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("TOP SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	up, err := filepath.Rel(filepath.Join(snapDir(root), "objects"), outside)
	if err != nil {
		t.Skip("no relative path between the two folders: " + err.Error())
	}
	if err := writeManifest(root, &snapManifest{ID: "1-aa", Name: "x", Files: map[string]snapEntry{"/a": {Obj: up}}}); err != nil {
		t.Fatal(err)
	}
	w := do("GET", "/api/snapshots/download?id=1-aa&path=/a", "")
	if w.Code == http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte("TOP SECRET")) {
		t.Fatalf("read a file outside the user's folder: %d %q", w.Code, w.Body.String())
	}
	do("POST", "/api/snapshots/restore", `{"id":"1-aa","path":"/"}`)
	if _, err := os.Stat(filepath.Join(root, "a")); err == nil {
		t.Error("restore copied a file from outside the user's folder")
	}
}

// The id inside a manifest is not trusted: it is used to build the path that gets deleted.
func TestManifestIDComesFromTheFileName(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(snapDir(root), "m")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1-aa.json"), []byte(`{"id":"../../../x","files":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(root, "1-aa")
	if err != nil || m.ID != "1-aa" {
		t.Fatalf("manifest id = %v, %v", m, err)
	}
}

// Only NestNAS's own metadata and temporary files may be left out of an encryption change.
// Anything else left out stays encrypted after the key is deleted.
func TestConversionSkipsOnlyOwnFiles(t *testing.T) {
	for _, rel := range []string{
		"bob/.upload-123.part", "bob/a/.dav-9.part", "bob/.search/faces/.people-1.part",
		"bob/.trash/1-aa/meta.json", "bob/.versions/0011/1-aa/meta.json", "bob/.snapshots/m/1-aa.json",
	} {
		if !convSkip(filepath.FromSlash(rel)) {
			t.Errorf("%s should be skipped", rel)
		}
	}
	for _, rel := range []string{
		"bob/meta.json", "bob/.trash/1-aa/item", "bob/.trash/1-aa/item/meta.json", "bob/.trash/1-aa/item/x/meta.json",
		"bob/.trash/1-aa/item/.snapshots/m/1-aa.json", "bob/a/.snapshots/x.json", "bob/.versions/0011/1-aa/item",
		"bob/.nestnas-notes", "bob/.movie.part", "bob/.upload-final.part",
	} {
		if convSkip(filepath.FromSlash(rel)) {
			t.Errorf("%s is the user's file and must be converted", rel)
		}
	}
}

// One bad record must not hide the rest of a snapshot: a hidden snapshot's stored copies are
// deleted by the next cleanup.
func TestDamagedSnapshotEntryKeepsTheRest(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	do := signedIn(t, s)
	root, err := s.userRoot("admin")
	if err != nil {
		t.Fatal(err)
	}
	objects := filepath.Join(snapDir(root), "objects")
	if err := os.MkdirAll(objects, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(objects, "2-bb"), []byte("good"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string]snapEntry{"/good": {Obj: "2-bb"}, "/bad": {Obj: "2-bX"}}
	if err := writeManifest(root, &snapManifest{ID: "1-aa", Name: "x", Files: files}); err != nil {
		t.Fatal(err)
	}
	gcObjects(root)
	if w := do("GET", "/api/snapshots/download?id=1-aa&path=/good", ""); w.Code != http.StatusOK || w.Body.String() != "good" {
		t.Fatalf("good entry: %d %q", w.Code, w.Body.String())
	}
	if w := do("GET", "/api/snapshots/download?id=1-aa&path=/bad", ""); w.Code != http.StatusNotFound {
		t.Errorf("bad entry: %d", w.Code)
	}
}

// Paths kept in the photo index are data on the drive: they must not be looked up outside it.
func TestStoredPathStaysInTheUsersFolder(t *testing.T) {
	root := filepath.Join("home", "users", "bob")
	for stored, want := range map[string]string{
		"/a/b.jpg":             filepath.Join(root, "a", "b.jpg"),
		"../../admin/c.jpg":    filepath.Join(root, "admin", "c.jpg"),
		"/../../../etc/passwd": filepath.Join(root, "etc", "passwd"),
	} {
		if got := storedPath(root, stored); got != want {
			t.Errorf("storedPath(%q) = %q, want %q", stored, got, want)
		}
	}
}
