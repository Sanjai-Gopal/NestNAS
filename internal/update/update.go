// Package update checks GitHub for a newer NestNAS release and installs it in place.
//
// Nothing is checked automatically: a request is made only when an admin presses "Check for
// updates". The download is the release file for this operating system and processor, verified
// against the release's SHA256SUMS before it replaces the running program.
package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Repo is the GitHub repository NestNAS is published from.
const Repo = "Saransh-Jainbu/nestnas"

const (
	RepoURL     = "https://github.com/" + Repo
	ReleasesURL = RepoURL + "/releases"
	IssuesURL   = RepoURL + "/issues/new/choose"
	WebsiteURL  = "https://nestnas.vercel.app"
)

// LatestAPI is the GitHub API address of the newest release (a variable so tests can use a
// local server).
var LatestAPI = "https://api.github.com/repos/" + Repo + "/releases/latest"

const maxBinary = 200 << 20 // refuse absurd downloads

var client = &http.Client{Timeout: 2 * time.Minute}

// Release describes the newest published release.
type Release struct {
	Version   string            `json:"version"` // e.g. "v0.4.0"
	Notes     string            `json:"notes"`
	URL       string            `json:"url"`
	Published time.Time         `json:"published"`
	Assets    map[string]string `json:"-"` // file name -> download address
}

// Latest asks GitHub for the newest release.
func Latest(ctx context.Context) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", LatestAPI, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "NestNAS-updater")
	resp, err := client.Do(req)
	if err != nil {
		return Release{}, errors.New("couldn't reach GitHub. Check this computer's internet connection")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return Release{}, errors.New("GitHub is limiting requests right now. Try again in an hour")
	}
	if resp.StatusCode != 200 {
		return Release{}, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	var gh struct {
		Tag       string    `json:"tag_name"`
		Body      string    `json:"body"`
		HTMLURL   string    `json:"html_url"`
		Published time.Time `json:"published_at"`
		Assets    []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&gh); err != nil {
		return Release{}, errors.New("unexpected answer from GitHub")
	}
	r := Release{Version: gh.Tag, Notes: gh.Body, URL: gh.HTMLURL, Published: gh.Published, Assets: map[string]string{}}
	for _, a := range gh.Assets {
		r.Assets[a.Name] = a.URL
	}
	return r, nil
}

// parse turns "v1.2.3" (or "1.2.3") into numbers; ok is false for anything else, such as a
// development build ("0.1.0-dev").
func parse(v string) (n [3]int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	if len(parts) != 3 {
		return n, false
	}
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 {
			return n, false
		}
		n[i] = x
	}
	return n, true
}

// IsRelease reports whether v is a released version number (not a development build).
func IsRelease(v string) bool { _, ok := parse(v); return ok }

// Newer reports whether latest is a higher version than current. Development builds are never
// considered older than a release, so they are not offered an update.
func Newer(latest, current string) bool {
	l, ok1 := parse(latest)
	c, ok2 := parse(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// AssetName is the release file for an operating system and processor ("" if none is published).
func AssetName(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "linux/amd64", "linux/arm64", "linux/arm":
		return "nestnas-linux-" + goarch
	case "darwin/amd64", "darwin/arm64":
		return "nestnas-macos-" + goarch
	case "windows/amd64", "windows/arm64":
		return "nestnas-windows-" + goarch + ".exe"
	}
	return ""
}

// ThisAsset is the release file for the computer this program runs on.
func ThisAsset() string { return AssetName(runtime.GOOS, runtime.GOARCH) }

// CanReplace reports whether the program file at exe can be replaced by this process (its
// folder must be writable), with a plain-English reason when it can't.
func CanReplace(exe string) (bool, string) {
	if exe == "" {
		return false, "This copy of NestNAS can't update itself. Download the new version from GitHub."
	}
	f, err := os.CreateTemp(filepath.Dir(exe), ".nestnas-update-*")
	if err != nil {
		return false, "NestNAS isn't allowed to change its own program file (" + exe + "). Run the installer again, or download the new version from GitHub."
	}
	name := f.Name()
	_ = f.Close()
	os.Remove(name)
	return true, ""
}

func download(ctx context.Context, url string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "NestNAS-updater")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("the download failed. Check the internet connection and try again")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("the download failed (GitHub answered %d)", resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return errors.New("the download was interrupted. Try again")
	}
	if n > limit {
		return errors.New("the download is larger than expected; nothing was changed")
	}
	return nil
}

// checksum finds the expected SHA-256 for name in a SHA256SUMS file.
func checksum(sums []byte, name string) string {
	sc := bufio.NewScanner(strings.NewReader(string(sums)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// Install downloads this computer's file from the release, checks it against the release's
// SHA256SUMS, and puts it in place of exe. The running program keeps working until it restarts.
// On any error the existing program is left untouched.
func Install(ctx context.Context, r Release, exe string) error {
	name := ThisAsset()
	url, ok := r.Assets[name]
	sumsURL, ok2 := r.Assets["SHA256SUMS"]
	if name == "" || !ok {
		return fmt.Errorf("release %s has no file for this computer (%s/%s)", r.Version, runtime.GOOS, runtime.GOARCH)
	}
	if !ok2 {
		return errors.New("the release has no checksum list, so it can't be verified; nothing was changed")
	}
	var sums strings.Builder
	if err := download(ctx, sumsURL, &sums, 64<<10); err != nil {
		return err
	}
	want := checksum([]byte(sums.String()), name)
	if want == "" {
		return errors.New("the release's checksum list doesn't include this computer's file; nothing was changed")
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".nestnas-update-*")
	if err != nil {
		return errors.New("NestNAS isn't allowed to change its own program file")
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed
	h := sha256.New()
	if err := download(ctx, url, io.MultiWriter(tmp, h), maxBinary); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return errors.New("the downloaded file doesn't match the release's checksum; nothing was changed")
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		// A running .exe can't be overwritten, but it can be renamed out of the way.
		old := exe + ".old"
		os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			return errors.New("couldn't move the old program aside; nothing was changed")
		}
		if err := os.Rename(tmpName, exe); err != nil {
			_ = os.Rename(old, exe)
			return errors.New("couldn't put the new program in place; nothing was changed")
		}
		return nil
	}
	if err := os.Rename(tmpName, exe); err != nil {
		return errors.New("couldn't put the new program in place; nothing was changed")
	}
	return nil
}
