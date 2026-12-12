package server

import (
	"os"
	"path/filepath"
	"testing"
)

// Switching encryption changes a photo's size on disk. The indexer must not notice, because
// people's names are attached to face keys made from the size and modification time.
func TestPhotoIdentitySurvivesEncryptionSwitch(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	s.home = t.TempDir()
	root := filepath.Join(s.st.StoragePath(), "users", "admin")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.jpg"), []byte("not really a photo"), 0o644); err != nil {
		t.Fatal(err)
	}
	only := func() photoFile {
		t.Helper()
		p := s.listPhotos(root)
		if len(p) != 1 {
			t.Fatalf("want 1 photo, got %d", len(p))
		}
		return p[0]
	}
	before := only()

	if _, err := s.vault.Init(s.st.StoragePath(), "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	if err := s.st.SetEncryption(true, false); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"encrypt", "decrypt"} {
		if _, failed, err := s.convertFiles(mode, false); failed > 0 {
			t.Fatal(mode, err)
		}
		if got := only(); got.size != before.size || got.mt != before.mt {
			t.Fatalf("after %s: size %d, mtime %d; want %d, %d", mode, got.size, got.mt, before.size, before.mt)
		}
	}
}

// Installs that already lost names to the old behaviour get them back when the photo is scanned
// again with its original size.
func TestNamesReturnAfterRescanWithOriginalSize(t *testing.T) {
	fx := &faceIndex{photos: map[string]*facePhoto{}, byKey: map[string]*faceRec{}, pd: peopleData{People: map[string]*personRec{}, Assign: map[string]string{}}}
	scan := func(size int64) string {
		emb := make([]float32, faceDim)
		emb[0] = 1
		key := faceKey(size, 7, 0)
		fx.setPhoto(&facePhoto{Path: "/a.jpg", Size: size, MTime: 7, Faces: []faceRec{{Key: key, Box: [4]float32{0, 0, 1, 1}, Score: 1, Emb: emb}}})
		fx.forget(map[string]bool{"/a.jpg": true})
		fx.assignNew()
		return fx.pd.People[fx.pd.Assign[key]].Name
	}
	scan(100)
	fx.pd.People[fx.pd.Assign[faceKey(100, 7, 0)]].Name = "Asha"
	if got := scan(156); got != "" {
		t.Fatalf("a different size should look like a new face, got %q", got)
	}
	if got := scan(100); got != "Asha" {
		t.Fatalf("name did not come back, got %q", got)
	}
}
