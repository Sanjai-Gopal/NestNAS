package server

// Movies: the videos in a user's "Movies" folder with posters, subtitles and a remembered
// position. Browsers play the original file where they can (/api/view); movies_stream.go converts
// the rest with ffmpeg, which is optional: without it everything else here still works.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
)

const (
	maxMovies   = 5000
	maxSubtitle = 5 << 20
	posterWidth = 320
)

// movieDemuxers maps each video extension to the ffmpeg input format. The format is always forced,
// so a playlist or script disguised as a video is never followed.
var movieDemuxers = map[string]string{
	".mp4": "mov", ".m4v": "mov", ".mov": "mov", ".mkv": "matroska", ".webm": "matroska",
	".avi": "avi", ".ts": "mpegts", ".m2ts": "mpegts",
}

// ffTool returns the path of ffmpeg or ffprobe, or "" if it isn't installed. It is looked up
// each time, so installing ffmpeg works without restarting NestNAS.
func ffTool(name string) string {
	if os.Getenv("NESTNAS_FFMPEG") == "off" {
		return ""
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	// launchd and some service managers start with a short PATH that misses Homebrew.
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
		if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return p
		}
	}
	return ""
}

func canConvert() bool { return ffTool("ffmpeg") != "" && ffTool("ffprobe") != "" }

// ---------- library ----------

type movie struct {
	Path     string  `json:"path"`
	Title    string  `json:"title"`
	Year     int     `json:"year,omitempty"`
	Size     int64   `json:"size"`
	Added    int64   `json:"added"`
	Position float64 `json:"position"`
	Duration float64 `json:"duration"`
	Watched  bool    `json:"watched"`
	At       int64   `json:"at,omitempty"` // when it was last watched
	Show     string  `json:"show,omitempty"`
	Season   int     `json:"season,omitempty"`
	Episode  int     `json:"episode,omitempty"`
	Name     string  `json:"name,omitempty"` // the episode's own name
}

var (
	yearRe    = regexp.MustCompile(`^[(\[]?((?:19|20)\d\d)[)\]]?$`)
	releaseRe = regexp.MustCompile(`(?i)(?:^|\s)(2160p|1080p|720p|480p|4k|uhd|hdr|hdr10|av1|amzn|proper|repack|blu-?ray|bdrip|brrip|web-?dl|webrip|hdrip|dvdrip|hdtv|x264|x265|h264|h265|hevc|remux|10bit)(?:$|\s).*`)
)

// movieTitle turns a file name such as "The.Matrix.1999.1080p.BluRay.mkv" into a title and year.
func movieTitle(name string) (string, int) {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	t := strings.NewReplacer(".", " ", "_", " ").Replace(base)
	// The last year after the first word wins: "Blade Runner 2049 2017" is from 2017, and a
	// name that is only a year ("1917") stays a title.
	year := 0
	words := strings.Fields(t)
	for i := len(words) - 1; i > 0; i-- {
		if m := yearRe.FindStringSubmatch(words[i]); m != nil {
			year, _ = strconv.Atoi(m[1])
			t = strings.Join(words[:i], " ")
			break
		}
	}
	t = releaseRe.ReplaceAllString(t, "")
	t = strings.Join(strings.Fields(strings.TrimRight(t, " -([")), " ")
	if t == "" {
		t = base
	}
	return t, year
}

var (
	episodeRe      = regexp.MustCompile(`(?i)(?:^|[ ._\-\[(])(?:s(\d{1,2})[ ._-]?e(\d{1,3})|(\d{1,2})x(\d\d))(?:$|[ ._\-\])])`)
	seasonFolderRe = regexp.MustCompile(`(?i)^(?:season|series|s)[ ._-]*\d+$`)
)

type episode struct {
	Show            string
	Season, Episode int
	Name            string
}

// movieEpisode recognises a TV episode such as "Show.S02E05.Name.mkv" or "Show 2x05.mkv". rel is
// the path inside the Movies folder: a file named only "S02E05.mkv" takes its show from the folder.
func movieEpisode(rel string) (episode, bool) {
	file := path.Base(rel)
	base := strings.TrimSuffix(file, path.Ext(file))
	m := episodeRe.FindStringSubmatchIndex(base)
	if m == nil {
		return episode{}, false
	}
	num := func(i int) int {
		if m[i] < 0 {
			return 0
		}
		n, _ := strconv.Atoi(base[m[i]:m[i+1]])
		return n
	}
	e := episode{Season: num(2) + num(6), Episode: num(4) + num(8)}
	clean := func(t string) string {
		t = strings.NewReplacer(".", " ", "_", " ").Replace(t)
		t = releaseRe.ReplaceAllString(t, "")
		return strings.Join(strings.Fields(strings.Trim(t, " -[]()")), " ")
	}
	e.Name = clean(base[m[1]:])
	if before := clean(base[:m[0]]); before != "" {
		e.Show, _ = movieTitle(before + ".x") // drops a year after the name
	}
	for dir := path.Dir(rel); e.Show == "" && dir != "." && dir != "/"; dir = path.Dir(dir) {
		if name := path.Base(dir); !seasonFolderRe.MatchString(name) {
			e.Show, _ = movieTitle(name + ".x")
		}
	}
	if e.Show == "" {
		return episode{}, false
	}
	return e, true
}

// moviesDir returns the name of the user's top-level Movies folder (any letter case), or "".
func moviesDir(root string) string {
	des, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, d := range des {
		if d.IsDir() && strings.EqualFold(d.Name(), "movies") {
			return d.Name()
		}
	}
	return ""
}

// movieLibrary lists the videos in the user's Movies folder: films by title, then episodes in
// order within each show.
func (s *Server) movieLibrary(user, root string) (dir string, items []movie) {
	items = []movie{}
	if dir = moviesDir(root); dir == "" {
		return
	}
	seen := s.watched(user)
	_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable folder must not hide the rest
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || movieDemuxers[strings.ToLower(filepath.Ext(p))] == "" {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		m := movie{Path: "/" + filepath.ToSlash(rel), Size: s.plainSize(p, fi), Added: fi.ModTime().Unix()}
		if e, ok := movieEpisode(strings.TrimPrefix(filepath.ToSlash(rel), dir+"/")); ok {
			m.Title, m.Show, m.Season, m.Episode, m.Name = e.Show, e.Show, e.Season, e.Episode, e.Name
		} else {
			m.Title, m.Year = movieTitle(d.Name())
		}
		if x, ok := seen[m.Path]; ok {
			m.Position, m.Duration, m.Watched, m.At = x.Pos, x.Dur, x.Done, x.At
		}
		items = append(items, m)
		if len(items) >= maxMovies {
			return fs.SkipAll
		}
		return nil
	})
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if x, y := strings.ToLower(a.Title), strings.ToLower(b.Title); x != y {
			return x < y
		}
		if a.Season != b.Season {
			return a.Season < b.Season
		}
		return a.Episode < b.Episode
	})
	return
}

// nextEpisode returns the episode that follows path in the same show, or nil.
func nextEpisode(items []movie, path string) *movie {
	for i, m := range items {
		if m.Path != path || m.Show == "" {
			continue
		}
		for _, n := range items[i+1:] {
			if !strings.EqualFold(n.Show, m.Show) {
				break
			}
			if n.Season != m.Season || n.Episode != m.Episode { // not a second copy of this one
				return &n
			}
		}
	}
	return nil
}

func (s *Server) moviesList(w http.ResponseWriter, r *http.Request, u config.User) {
	root, err := s.userRoot(u.Name)
	if err != nil {
		jerr(w, 500, "can't open your folder")
		return
	}
	dir, items := s.movieLibrary(u.Name, root)
	jsonOut(w, 200, map[string]interface{}{"folder": dir, "items": items, "convert": canConvert()})
}

// movieFile resolves a video inside the user's folder.
func (s *Server) movieFile(u config.User, rel string) (abs, demuxer string, ok bool) {
	_, abs, err := s.resolve(u, rel)
	if err != nil {
		return "", "", false
	}
	demuxer = movieDemuxers[strings.ToLower(filepath.Ext(abs))]
	fi, err := os.Stat(abs)
	if demuxer == "" || err != nil || !fi.Mode().IsRegular() {
		return "", "", false
	}
	return abs, demuxer, true
}

// ---------- probing ----------

type movieTrack struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Lang  string `json:"lang,omitempty"`
}

type movieInfo struct {
	Duration float64      `json:"duration"`
	Video    string       `json:"video"` // codec, e.g. h264 or hevc
	Audio    []movieTrack `json:"audio"` // ID is the audio stream number
	AudioIn  string       `json:"audio_codec"`
	Channels []int        `json:"-"` // per audio stream
	Subs     []movieTrack `json:"subs"`
	Width    int          `json:"width"`
	Height   int          `json:"height"`
	TenBit   bool         `json:"ten_bit"`
	HDR      string       `json:"hdr,omitempty"` // the HDR transfer curve, if any
}

type probeCache struct {
	mu sync.Mutex
	m  map[string]movieInfo
}

// textSubs are the embedded subtitle formats that can be turned into WebVTT. Picture subtitles
// (Blu-ray, DVD) can't, so they are drawn onto the video while it is converted.
var (
	textSubs    = map[string]bool{"subrip": true, "ass": true, "ssa": true, "mov_text": true, "webvtt": true, "text": true}
	pictureSubs = map[string]bool{"hdmv_pgs_subtitle": true, "dvd_subtitle": true, "dvb_subtitle": true, "xsub": true}
)

func trackLabel(n int, lang, title string) string {
	l := strings.TrimSpace(title)
	if lang != "" && lang != "und" {
		if l != "" {
			l += " (" + lang + ")"
		} else {
			l = lang
		}
	}
	if l == "" {
		l = "Track " + strconv.Itoa(n+1)
	}
	return l
}

func parseProbe(b []byte) (movieInfo, error) {
	var p struct {
		Format  struct{ Duration string }
		Streams []struct {
			Type        string            `json:"codec_type"`
			Codec       string            `json:"codec_name"`
			Channels    int               `json:"channels"`
			Width       int               `json:"width"`
			Height      int               `json:"height"`
			PixFmt      string            `json:"pix_fmt"`
			Tags        map[string]string `json:"tags"`
			Disposition map[string]int    `json:"disposition"`
			Transfer    string            `json:"color_transfer"`
			Duration    string            `json:"duration"`
		}
	}
	info := movieInfo{Audio: []movieTrack{}, Subs: []movieTrack{}}
	if err := json.Unmarshal(b, &p); err != nil {
		return info, err
	}
	info.Duration, _ = strconv.ParseFloat(p.Format.Duration, 64)
	audio, subs := 0, 0
	longest, videoKnown := 0.0, false // of the picture and sound tracks
	for _, st := range p.Streams {
		if st.Type == "audio" || st.Type == "video" && st.Disposition["attached_pic"] == 0 {
			if d := trackSeconds(st.Duration, st.Tags); d > 0 {
				longest, videoKnown = max(longest, d), videoKnown || st.Type == "video"
			}
		}
		switch st.Type {
		case "video":
			if info.Video == "" && st.Disposition["attached_pic"] == 0 {
				info.Video, info.Width, info.Height = st.Codec, st.Width, st.Height
				info.TenBit = strings.Contains(st.PixFmt, "10") || strings.Contains(st.PixFmt, "12")
				if st.Transfer == "smpte2084" || st.Transfer == "arib-std-b67" {
					info.HDR = st.Transfer
				}
			}
		case "audio":
			if audio == 0 {
				info.AudioIn = st.Codec
			}
			label := trackLabel(audio, st.Tags["language"], st.Tags["title"])
			switch st.Channels {
			case 6:
				label += ", 5.1"
			case 8:
				label += ", 7.1"
			}
			info.Audio = append(info.Audio, movieTrack{strconv.Itoa(audio), label, st.Tags["language"]})
			info.Channels = append(info.Channels, st.Channels)
			audio++
		case "subtitle":
			label := trackLabel(subs, st.Tags["language"], st.Tags["title"])
			if textSubs[st.Codec] {
				info.Subs = append(info.Subs, movieTrack{"s:" + strconv.Itoa(subs), label, st.Tags["language"]})
			} else if pictureSubs[st.Codec] {
				info.Subs = append(info.Subs, movieTrack{"b:" + strconv.Itoa(subs), label, st.Tags["language"]})
			}
			subs++
		}
	}
	// The file's own length is its longest track, and a subtitle that runs past the picture
	// would leave the player waiting for video that does not exist.
	if videoKnown && longest < info.Duration {
		info.Duration = longest
	}
	return info, nil
}

// trackSeconds reads a track's length, which MP4 gives as seconds and Matroska as a
// "DURATION" tag of the form 01:02:03.5. It returns 0 if neither is there.
func trackSeconds(seconds string, tags map[string]string) float64 {
	if d, err := strconv.ParseFloat(seconds, 64); err == nil {
		return d
	}
	for k, v := range tags {
		if k != "DURATION" && !strings.HasPrefix(k, "DURATION-") {
			continue
		}
		parts := strings.Split(v, ":")
		if len(parts) != 3 {
			continue
		}
		h, e1 := strconv.Atoi(parts[0])
		mins, e2 := strconv.Atoi(parts[1])
		sec, e3 := strconv.ParseFloat(parts[2], 64)
		if e1 == nil && e2 == nil && e3 == nil {
			return float64(h*3600+mins*60) + sec
		}
	}
	return 0
}

// probe reads a video's duration and tracks with ffprobe, remembering the answer per file version.
func (s *Server) probe(ctx context.Context, abs, demuxer string) (movieInfo, error) {
	fi, err := os.Stat(abs)
	if err != nil {
		return movieInfo{}, err
	}
	key := abs + "|" + strconv.FormatInt(fi.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(fi.Size(), 10)
	s.probes.mu.Lock()
	info, ok := s.probes.m[key]
	s.probes.mu.Unlock()
	if ok {
		return info, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd, done, err := s.ffCommand(ctx, ffTool("ffprobe"), abs, demuxer,
		[]string{"-v", "error", "-print_format", "json", "-show_format", "-show_streams"}, nil)
	if err != nil {
		return movieInfo{}, err
	}
	defer done()
	out, err := cmd.Output()
	if err != nil {
		return movieInfo{}, err
	}
	if info, err = parseProbe(out); err != nil {
		return movieInfo{}, err
	}
	s.probes.mu.Lock()
	if s.probes.m == nil || len(s.probes.m) > 2000 {
		s.probes.m = map[string]movieInfo{}
	}
	s.probes.m[key] = info
	s.probes.mu.Unlock()
	return info, nil
}

func (s *Server) movieInfoAPI(w http.ResponseWriter, r *http.Request, u config.User) {
	rel := r.URL.Query().Get("path")
	abs, demuxer, ok := s.movieFile(u, rel)
	if !ok {
		jerr(w, 404, "video not found")
		return
	}
	info := movieInfo{Audio: []movieTrack{}, Subs: []movieTrack{}}
	convert := canConvert()
	if convert {
		p, err := s.probe(r.Context(), abs, demuxer)
		if err != nil || p.Video == "" {
			convert = false // damaged or unknown: the browser may still manage the original
		} else {
			info = p
		}
	}
	// Subtitle files next to the video come first: someone put them there on purpose.
	subs := []movieTrack{}
	for _, name := range sidecarSubs(abs) {
		if styled(name) && !convert {
			continue
		}
		label, lang := subLabel(abs, name)
		subs = append(subs, movieTrack{"f:" + name, label, lang})
	}
	info.Subs = append(subs, info.Subs...)
	title, year := movieTitle(filepath.Base(abs))
	clean := path.Clean("/" + rel)
	out := map[string]interface{}{"info": info, "title": title, "year": year, "convert": convert, "position": s.watched(u.Name)[clean].Pos}
	if root, err := s.userRoot(u.Name); err == nil {
		_, items := s.movieLibrary(u.Name, root)
		for _, m := range items {
			if m.Path == clean && m.Show != "" {
				out["title"], out["year"] = fmt.Sprintf("%s · S%d E%d", m.Show, m.Season, m.Episode), 0
			}
		}
		if n := nextEpisode(items, clean); n != nil {
			out["next"] = n
		}
	}
	jsonOut(w, 200, out)
}

// ---------- subtitles ----------

var subExts = map[string]bool{".srt": true, ".vtt": true, ".ass": true, ".ssa": true}

// styled subtitle files need ffmpeg to become WebVTT.
func styled(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".ass" || ext == ".ssa"
}

// sidecarSubs lists subtitle files for a video: "Name.srt" or "Name.en.ass" beside "Name.mkv", and,
// when the folder holds only that video, everything in it and in its "Subs" folder. Names are
// relative to the video's folder.
func sidecarSubs(abs string) []string {
	dir := filepath.Dir(abs)
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	videos := 0
	for _, d := range des {
		if movieDemuxers[strings.ToLower(filepath.Ext(d.Name()))] != "" {
			videos++
		}
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs)))
	var out []string
	for _, d := range des {
		name := d.Name()
		if d.IsDir() && videos == 1 && (strings.EqualFold(name, "subs") || strings.EqualFold(name, "subtitles")) {
			inner, _ := os.ReadDir(filepath.Join(dir, name))
			for _, f := range inner {
				if f.Type().IsRegular() && subExts[strings.ToLower(filepath.Ext(f.Name()))] {
					out = append(out, name+"/"+f.Name())
				}
			}
		}
		if !d.Type().IsRegular() || !subExts[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
		if videos == 1 || stem == base || strings.HasPrefix(stem, base+".") {
			out = append(out, name)
		}
	}
	return out
}

// subLabel names a subtitle file by what its name adds to the video's, which is usually the language.
func subLabel(abs, name string) (label, lang string) {
	base := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	label = strings.TrimSuffix(path.Base(name), path.Ext(name))
	if len(label) >= len(base) && strings.EqualFold(label[:len(base)], base) {
		label = strings.TrimLeft(label[len(base):], ". _-")
	}
	if label == "" {
		return "Subtitles", ""
	}
	if n := len(label); n == 2 || n == 3 {
		lang = strings.ToLower(label)
	}
	return label, lang
}

var srtTime = regexp.MustCompile(`(\d\d:\d\d:\d\d),(\d{3})`)

// toVTT turns SubRip (or WebVTT) text into WebVTT. Old subtitle files are often Latin-1.
func toVTT(b []byte) []byte {
	if !utf8.Valid(b) {
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		b = []byte(string(r))
	}
	t := strings.ReplaceAll(strings.TrimPrefix(string(b), "\ufeff"), "\r", "")
	if strings.HasPrefix(t, "WEBVTT") {
		return []byte(t)
	}
	return []byte("WEBVTT\n\n" + srtTime.ReplaceAllString(t, "$1.$2"))
}

func (s *Server) movieSubs(w http.ResponseWriter, r *http.Request, u config.User) {
	abs, demuxer, ok := s.movieFile(u, r.URL.Query().Get("path"))
	if !ok {
		jerr(w, 404, "video not found")
		return
	}
	id := r.URL.Query().Get("id")
	var out []byte
	if name, isFile := strings.CutPrefix(id, "f:"); isFile {
		// Only a file that sidecarSubs found, so the id can never point anywhere else.
		for _, n := range sidecarSubs(abs) {
			if n != name {
				continue
			}
			file := filepath.Join(filepath.Dir(abs), filepath.FromSlash(n))
			if styled(n) {
				out = s.webVTT(r.Context(), file, "ass", "0:s:0")
				continue
			}
			rs, _, done, err := s.openContent(file)
			if err != nil {
				contentErr(w, err)
				return
			}
			b, err := io.ReadAll(io.LimitReader(rs, maxSubtitle))
			done()
			if err != nil {
				jerr(w, 500, "can't read the subtitles")
				return
			}
			out = toVTT(b)
		}
	} else if n, err := strconv.Atoi(strings.TrimPrefix(id, "s:")); err == nil && n >= 0 && n < 100 {
		out = s.webVTT(r.Context(), abs, demuxer, "0:s:"+strconv.Itoa(n))
	}
	if len(out) == 0 {
		jerr(w, 404, "no such subtitles")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/vtt; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(out)
}

// webVTT has ffmpeg turn one subtitle track into WebVTT; it returns nil if it can't.
func (s *Server) webVTT(ctx context.Context, abs, demuxer, track string) []byte {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd, done, err := s.ffCommand(ctx, ffTool("ffmpeg"), abs, demuxer,
		[]string{"-v", "error", "-nostdin"}, []string{"-map", track, "-f", "webvtt", "pipe:1"})
	if err != nil {
		return nil
	}
	defer done()
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return out
}

// ---------- posters ----------

// posterFile picks a picture for a video: "Name.jpg" beside it, or poster/folder/cover in a folder
// that holds only that one video.
func posterFile(abs string) string {
	dir := filepath.Dir(abs)
	des, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	pics, videos := map[string]string{}, 0
	for _, d := range des {
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if movieDemuxers[ext] != "" {
			videos++
		}
		if d.Type().IsRegular() && thumbExt[ext] {
			pics[strings.ToLower(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))] = filepath.Join(dir, d.Name())
		}
	}
	if p := pics[strings.ToLower(strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs)))]; p != "" {
		return p
	}
	isEpisode := episodeRe.MatchString(strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs)))
	if videos == 1 && !isEpisode {
		for _, n := range []string{"poster", "folder", "cover"} {
			if pics[n] != "" {
				return pics[n]
			}
		}
	}
	return ""
}

func (s *Server) moviePoster(w http.ResponseWriter, r *http.Request, u config.User) {
	abs, demuxer, ok := s.movieFile(u, r.URL.Query().Get("path"))
	if !ok {
		jerr(w, 404, "video not found")
		return
	}
	src := posterFile(abs)
	if src == "" {
		if !canConvert() {
			jerr(w, 404, "no poster")
			return
		}
		src = abs
	}
	fi, err := os.Stat(src)
	if err != nil {
		jerr(w, 404, "no poster")
		return
	}
	key := "movie|" + src + "|" + strconv.FormatInt(fi.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(fi.Size(), 10)
	b, ok := s.thumbs.get(key)
	if !ok {
		select {
		case s.thumbSem <- struct{}{}:
			defer func() { <-s.thumbSem }()
		case <-r.Context().Done():
			return
		}
		if src == abs {
			b, err = s.frame(r.Context(), abs, demuxer)
		} else {
			var rs io.ReadSeeker
			var done func()
			if rs, _, done, err = s.openContent(src); err == nil {
				b, err = makeThumb(rs, posterWidth*2)
				done()
			}
		}
		if err != nil || len(b) == 0 {
			jerr(w, 404, "no poster")
			return
		}
		s.thumbs.put(key, b)
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "private, max-age=3600")
	if s.encrypted() {
		h.Set("Cache-Control", "no-store")
	}
	_, _ = w.Write(b)
}

// frame takes one picture from early in the video (past the opening logos where possible).
func (s *Server) frame(ctx context.Context, abs, demuxer string) ([]byte, error) {
	info, err := s.probe(ctx, abs, demuxer)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	filter := "scale=" + strconv.Itoa(posterWidth*2) + ":-2"
	if info.HDR != "" && canToneMap(ffTool("ffmpeg")) {
		filter += "," + toneMap(info.HDR)
	}
	cmd, done, err := s.ffCommand(ctx, ffTool("ffmpeg"), abs, demuxer,
		[]string{"-v", "error", "-nostdin", "-ss", strconv.FormatFloat(info.Duration*0.15, 'f', 2, 64)},
		[]string{"-map", "0:v:0", "-frames:v", "1", "-vf", filter, "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1"})
	if err != nil {
		return nil, err
	}
	defer done()
	return cmd.Output()
}

// ---------- remembered position ----------

type watch struct {
	Pos  float64 `json:"pos"`
	Dur  float64 `json:"dur"`
	At   int64   `json:"at"`
	Done bool    `json:"done,omitempty"`
}

// watchStore keeps user -> video path -> position in <home>/watch.json.
type watchStore struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]map[string]watch
}

func (s *Server) watchFile() string { return filepath.Join(s.home, "watch.json") }

// loadWatch must be called with s.watch.mu held.
func (s *Server) loadWatch() {
	if s.watch.loaded {
		return
	}
	s.watch.loaded, s.watch.m = true, map[string]map[string]watch{}
	if s.home == "" {
		return
	}
	if b, err := os.ReadFile(s.watchFile()); err == nil {
		_ = json.Unmarshal(b, &s.watch.m)
	}
}

// saveWatch must be called with s.watch.mu held.
func (s *Server) saveWatch() {
	if s.home == "" {
		return
	}
	b, err := json.Marshal(s.watch.m)
	if err != nil {
		return
	}
	tmp := s.watchFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.watchFile())
	}
}

func (s *Server) watched(user string) map[string]watch {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	s.loadWatch()
	out := map[string]watch{}
	for k, v := range s.watch.m[user] {
		out[k] = v
	}
	return out
}

func (s *Server) setWatch(user, rel string, pos, dur float64) {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	s.loadWatch()
	if s.watch.m[user] == nil {
		s.watch.m[user] = map[string]watch{}
	}
	x := watch{Pos: pos, Dur: dur, At: time.Now().Unix()}
	switch {
	case dur > 0 && pos >= dur*0.92: // into the credits: finished, start from the beginning next time
		x.Pos, x.Done = 0, true
	case pos < 30: // barely started: nothing to resume
		x.Pos, x.Done = 0, s.watch.m[user][rel].Done
	}
	s.watch.m[user][rel] = x
	s.saveWatch()
}

// moveWatch carries positions along when a file or folder is moved or renamed.
func (s *Server) moveWatch(user, from, to string) {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	s.loadWatch()
	from, to = path.Clean("/"+from), path.Clean("/"+to)
	moved := map[string]watch{}
	for k, v := range s.watch.m[user] {
		if k == from || strings.HasPrefix(k, from+"/") {
			moved[to+k[len(from):]] = v
			delete(s.watch.m[user], k)
		}
	}
	if len(moved) == 0 {
		return
	}
	for k, v := range moved {
		s.watch.m[user][k] = v
	}
	s.saveWatch()
}

func (s *Server) forgetWatch(user string) {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	s.loadWatch()
	if _, ok := s.watch.m[user]; ok {
		delete(s.watch.m, user)
		s.saveWatch()
	}
}

func (s *Server) moviePosition(w http.ResponseWriter, r *http.Request, u config.User) {
	var d struct {
		Path     string  `json:"path"`
		Position float64 `json:"position"`
		Duration float64 `json:"duration"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	if _, _, ok := s.movieFile(u, d.Path); !ok || d.Position < 0 || d.Duration < 0 {
		jerr(w, 400, "bad request")
		return
	}
	s.setWatch(u.Name, path.Clean("/"+d.Path), d.Position, d.Duration)
	jsonOut(w, 200, map[string]bool{"ok": true})
}

// markWatched records that the viewer has seen a video, or forgets it was ever opened.
func (s *Server) markWatched(user, rel string, done bool) {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	s.loadWatch()
	if !done {
		delete(s.watch.m[user], rel)
	} else {
		if s.watch.m[user] == nil {
			s.watch.m[user] = map[string]watch{}
		}
		s.watch.m[user][rel] = watch{Dur: s.watch.m[user][rel].Dur, At: time.Now().Unix(), Done: true}
	}
	s.saveWatch()
}

func (s *Server) movieWatched(w http.ResponseWriter, r *http.Request, u config.User) {
	var d struct {
		Path    string `json:"path"`
		Watched bool   `json:"watched"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	if _, _, ok := s.movieFile(u, d.Path); !ok {
		jerr(w, 400, "bad request")
		return
	}
	s.markWatched(u.Name, path.Clean("/"+d.Path), d.Watched)
	jsonOut(w, 200, map[string]bool{"ok": true})
}

// movieQuery rebuilds the query string that names one converted stream.
func movieQuery(q url.Values) string {
	out := url.Values{}
	for _, k := range []string{"path", "h", "a", "s", "v"} {
		out.Set(k, q.Get(k))
	}
	return out.Encode()
}
