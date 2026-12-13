package server

// Converted playback. One ffmpeg process per viewer writes fragmented MP4 to a pipe; NestNAS cuts
// it into 6-second pieces and hands them to the player (Media Source where the browser has it,
// HLS on iPhone). Nothing converted or decrypted is ever written to disk. ffmpeg only runs a
// little ahead of the player, and seeking far away restarts it at the new place.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/auth"
	"github.com/Saransh-Jainbu/nestnas/internal/config"
)

const (
	segmentSeconds = 6
	segmentsAhead  = 4 // how far ffmpeg may run ahead of the player
	segmentsBehind = 2 // kept for a player that asks again
	maxStreams     = 2 // converting is heavy; an old laptop can't do many at once
	streamIdle     = 90 * time.Second
	maxBox         = 128 << 20
)

// ---------- input ----------

// ffSource lets ffmpeg read an encrypted video, decrypted on the fly, from a loopback-only
// listener. The secret is passed in the environment (which other accounts can't read), not on
// the command line (which they can).
type ffSource struct {
	mu   sync.Mutex
	addr string
	open map[string]string // secret -> file
}

func (s *Server) sourceAddr() (string, error) {
	s.source.mu.Lock()
	defer s.source.mu.Unlock()
	if s.source.addr != "" {
		return s.source.addr, nil
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s.source.addr, s.source.open = l.Addr().String(), map[string]string{}
	srv := &http.Server{Handler: http.HandlerFunc(s.serveSource), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	return s.source.addr, nil
}

func (s *Server) serveSource(w http.ResponseWriter, r *http.Request) {
	secret := ""
	if h, ok := strings.CutPrefix(r.Header.Get("Proxy-Authorization"), "Basic "); ok {
		probe := &http.Request{Header: http.Header{"Authorization": {"Basic " + h}}}
		_, secret, _ = probe.BasicAuth()
	}
	s.source.mu.Lock()
	abs := s.source.open[secret]
	s.source.mu.Unlock()
	if abs == "" {
		w.Header().Set("Proxy-Authenticate", `Basic realm="nestnas"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	if s.locked() {
		w.WriteHeader(http.StatusLocked)
		return
	}
	rs, fi, done, err := s.openContent(abs)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer done()
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", fi.ModTime(), rs)
}

// ffCommand builds an ffmpeg or ffprobe call that reads one video. before goes ahead of the input,
// after follows it. done must be called once the process has finished.
func (s *Server) ffCommand(ctx context.Context, tool, abs, demuxer string, before, after []string) (cmd *exec.Cmd, done func(), err error) {
	if tool == "" {
		return nil, nil, errors.New("ffmpeg is not installed")
	}
	rs, _, closeFile, err := s.openContent(abs)
	if err != nil {
		return nil, nil, err
	}
	_, plain := rs.(*os.File)
	closeFile()

	input, protocols, env := "file:"+abs, "file", []string(nil)
	done = func() {}
	if !plain {
		addr, err := s.sourceAddr()
		if err != nil {
			return nil, nil, err
		}
		secret := auth.Token(16)
		s.source.mu.Lock()
		s.source.open[secret] = abs
		s.source.mu.Unlock()
		done = func() {
			s.source.mu.Lock()
			delete(s.source.open, secret)
			s.source.mu.Unlock()
		}
		input, protocols = "http://nestnas.invalid/video", "http,tcp"
		for _, e := range os.Environ() {
			if k, _, _ := strings.Cut(e, "="); !strings.HasSuffix(strings.ToLower(k), "_proxy") {
				env = append(env, e)
			}
		}
		env = append(env, "http_proxy=http://nestnas:"+secret+"@"+addr)
	}
	args := append(append([]string{}, before...), "-protocol_whitelist", protocols, "-f", demuxer, "-i", input)
	cmd = exec.CommandContext(ctx, tool, append(args, after...)...)
	cmd.Env = env
	return cmd, done, nil
}

// ---------- cutting the MP4 stream ----------

// readBox reads one top-level MP4 box.
func readBox(r io.Reader) (kind string, box []byte, err error) {
	head := make([]byte, 8)
	if _, err = io.ReadFull(r, head); err != nil {
		return
	}
	size := int64(binary.BigEndian.Uint32(head))
	kind = string(head[4:8])
	if size == 1 { // 64-bit size follows
		big := make([]byte, 8)
		if _, err = io.ReadFull(r, big); err != nil {
			return
		}
		head = append(head, big...)
		size = int64(binary.BigEndian.Uint64(big))
	}
	if size < int64(len(head)) || size > maxBox {
		return kind, nil, errors.New("bad MP4 box")
	}
	box = make([]byte, size)
	copy(box, head)
	_, err = io.ReadFull(r, box[len(head):])
	return
}

// fixStartTimes sets negative start times to zero. The AAC encoder begins a few milliseconds
// before zero, which the MP4 field (tfdt, unsigned) can't hold, so a strict player would read it
// as a time far in the future.
func fixStartTimes(boxes []byte) {
	for len(boxes) >= 8 {
		size := int(binary.BigEndian.Uint32(boxes))
		if size < 8 || size > len(boxes) {
			return
		}
		body := boxes[8:size]
		switch string(boxes[4:8]) {
		case "moof", "traf":
			fixStartTimes(body)
		case "tfdt": // version, flags, then a 32-bit time (version 0) or a 64-bit one (version 1)
			width := 4
			if len(body) > 0 && body[0] == 1 {
				width = 8
			}
			if len(body) >= 4+width && body[4]&0x80 != 0 {
				clear(body[4 : 4+width])
			}
		}
		boxes = boxes[size:]
	}
}

// splitFragments calls init once with the header (ftyp+moov), then fragment for each moof+mdat,
// until the stream ends or a callback returns false.
func splitFragments(r io.Reader, init func([]byte) bool, fragment func([]byte) bool) error {
	var buf []byte
	for {
		kind, box, err := readBox(r)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		switch kind {
		case "ftyp", "moof", "styp", "sidx":
			buf = append(buf, box...)
		case "moov":
			if !init(append(buf, box...)) {
				return nil
			}
			buf = nil
		case "mdat":
			fixStartTimes(buf)
			if !fragment(append(buf, box...)) {
				return nil
			}
			buf = nil
		}
	}
}

// ---------- sessions ----------

type stream struct {
	mu     sync.Mutex
	cond   *sync.Cond
	key    string
	init   []byte
	frags  map[int][]byte
	next   int // number of the next fragment ffmpeg will produce
	want   int // newest fragment the player asked for
	ended  bool
	closed bool
	used   time.Time
	cancel context.CancelFunc
}

type streams struct {
	mu sync.Mutex
	m  map[string]*stream // by viewer
}

func newStream(key string, first int) *stream {
	st := &stream{key: key, frags: map[int][]byte{}, next: first, want: first, used: time.Now()}
	st.cond = sync.NewCond(&st.mu)
	return st
}

func (st *stream) stop() {
	st.mu.Lock()
	st.closed = true
	st.cond.Broadcast()
	st.mu.Unlock()
	if st.cancel != nil {
		st.cancel()
	}
}

// produce reads ffmpeg's output, holding it back when it is far enough ahead of the player.
func (st *stream) produce(r io.Reader) {
	_ = splitFragments(r, func(b []byte) bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		st.init = b
		st.cond.Broadcast()
		return !st.closed
	}, func(b []byte) bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		for !st.closed && st.next > st.want+segmentsAhead {
			st.cond.Wait()
		}
		if st.closed {
			return false
		}
		st.frags[st.next] = b
		st.next++
		for n := range st.frags {
			if n < st.want-segmentsBehind {
				delete(st.frags, n)
			}
		}
		st.cond.Broadcast()
		return true
	})
	st.mu.Lock()
	st.ended = true
	st.cond.Broadcast()
	st.mu.Unlock()
}

// replaced reports whether this run of ffmpeg was stopped, as opposed to failing.
func (st *stream) replaced() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.closed
}

// serves reports whether this run of ffmpeg has, or will soon have, fragment n.
func (st *stream) serves(n int) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return false
	}
	if _, ok := st.frags[n]; ok {
		return true
	}
	return n >= st.next && n <= st.next+segmentsAhead
}

// get waits for fragment n, or for the header when n < 0.
func (st *stream) get(ctx context.Context, n int) []byte {
	stopWake := context.AfterFunc(ctx, func() {
		st.mu.Lock()
		st.cond.Broadcast()
		st.mu.Unlock()
	})
	defer stopWake()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.used = time.Now()
	if n > st.want || n >= 0 && n < st.want-segmentsBehind {
		st.want = n
		st.cond.Broadcast()
	}
	for {
		b := st.init
		if n >= 0 {
			b = st.frags[n]
		}
		if b != nil || st.ended || st.closed || ctx.Err() != nil {
			return b
		}
		st.cond.Wait()
	}
}

var errBusy = errors.New("Two videos are already being converted. Close one and try again.")

// streamArgs are the choices that make one converted stream.
type streamArgs struct {
	abs, demuxer  string
	height, audio int
	channels      int    // of the chosen audio track; 0 = no audio
	burn          int    // picture subtitle stream drawn onto the video, or -1
	hdr           string // transfer curve to tone-map to normal colours, or ""
}

// convertThreads caps ffmpeg: past this, more threads mostly cost memory.
func convertThreads() string { return strconv.Itoa(min(runtime.NumCPU(), 8)) }

// toneMap turns HDR into normal colours; without it a converted HDR film looks washed out.
// 203 nits is HDR's standard white, and mobius leaves everything below the highlights alone.
func toneMap(transfer string) string {
	return "zscale=tin=" + transfer + ":min=bt2020nc:pin=bt2020:t=linear:npl=203,format=gbrpf32le," +
		"zscale=p=bt709,tonemap=tonemap=mobius:desat=0,zscale=t=bt709:m=bt709:r=tv,format=yuv420p"
}

var toneMappers sync.Map // ffmpeg path -> bool

// canToneMap reports whether this ffmpeg has the zscale filter; not every build does.
func canToneMap(ffmpeg string) bool {
	if v, ok := toneMappers.Load(ffmpeg); ok {
		return v.(bool)
	}
	out, err := exec.Command(ffmpeg, "-hide_banner", "-filters").Output()
	has := err == nil && strings.Contains(string(out), " zscale ") && strings.Contains(string(out), " tonemap ")
	toneMappers.Store(ffmpeg, has)
	return has
}

func ffmpegOutput(a streamArgs, start int) []string {
	scale := "scale=trunc(iw/2)*2:trunc(ih/2)*2"
	if a.height > 0 {
		scale = "scale=-2:'trunc(min(" + strconv.Itoa(a.height) + "\\,ih)/2)*2'"
	}
	at := strconv.Itoa(start * segmentSeconds)
	var out []string
	if a.burn >= 0 {
		// Subtitle pictures are laid on the full-size video, bottom-aligned (a cropped film has a
		// shorter frame than its subtitles), and the result is scaled.
		video, prep := "[0:v:0]", ""
		if a.hdr != "" { // before the overlay, so the subtitles keep their own colours
			video, prep = "[sdr]", "[0:v:0]"+toneMap(a.hdr)+"[sdr];"
		}
		graph := fmt.Sprintf("%s%s[0:s:%d]overlay=x=(W-w)/2:y=H-h:eof_action=pass[sub];[sub]%s[v]", prep, video, a.burn, scale)
		out = []string{"-filter_complex", graph, "-map", "[v]"}
	} else {
		if a.hdr != "" { // after scaling, which makes it much cheaper
			scale += "," + toneMap(a.hdr)
		}
		out = []string{"-map", "0:v:0", "-vf", scale}
	}
	if a.channels > 0 {
		channels, rate := "2", "192k"
		if a.channels >= 6 { // keep surround sound; 7.1 becomes 5.1
			channels, rate = "6", "448k"
		}
		out = append(out, "-map", "0:a:"+strconv.Itoa(a.audio), "-c:a", "aac", "-ac", channels, "-b:a", rate)
	}
	return append(out, "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1",
		"-threads", convertThreads(), "-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p", "-profile:v", "high",
		"-g", "100000", "-sc_threshold", "0",
		"-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", segmentSeconds),
		"-output_ts_offset", at, "-muxdelay", "0",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof+frag_discont+negative_cts_offsets",
		"-f", "mp4", "pipe:1")
}

// startStream runs ffmpeg from fragment number start.
func (s *Server) startStream(key string, a streamArgs, start int) (*stream, error) {
	st := newStream(key, start)
	ctx, cancel := context.WithCancel(context.Background())
	cmd, done, err := s.ffCommand(ctx, ffTool("ffmpeg"), a.abs, a.demuxer,
		[]string{"-v", "error", "-nostdin", "-threads", convertThreads(), "-ss", strconv.Itoa(start * segmentSeconds)}, ffmpegOutput(a, start))
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		done()
		return nil, err
	}
	st.cancel = cancel
	go func() {
		st.produce(out)
		cancel()
		_ = cmd.Wait()
		done()
	}()
	return st, nil
}

// streamFor returns the viewer's running stream if it can supply fragment n, else starts one there.
func (s *Server) streamFor(viewer, key string, a streamArgs, n int) (*stream, error) {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	if s.streams.m == nil {
		s.streams.m = map[string]*stream{}
		go s.reapStreams()
	}
	old := s.streams.m[viewer]
	if old != nil && old.key == key && (n < 0 || old.serves(n)) {
		return old, nil
	}
	if old != nil {
		old.stop()
		delete(s.streams.m, viewer)
	}
	if len(s.streams.m) >= maxStreams {
		// Make room by dropping a stream nobody has touched for a while.
		for v, st := range s.streams.m {
			st.mu.Lock()
			idle := time.Since(st.used) > 20*time.Second
			st.mu.Unlock()
			if idle {
				st.stop()
				delete(s.streams.m, v)
				break
			}
		}
	}
	if len(s.streams.m) >= maxStreams {
		return nil, errBusy
	}
	if n < 0 {
		n = 0
	}
	st, err := s.startStream(key, a, n)
	if err != nil {
		return nil, err
	}
	s.streams.m[viewer] = st
	return st, nil
}

func (s *Server) reapStreams() {
	for range time.Tick(10 * time.Second) {
		s.stopStreams(func(_ string, st *stream) bool {
			st.mu.Lock()
			defer st.mu.Unlock()
			return time.Since(st.used) > streamIdle
		})
	}
}

// stopStreams ends the matching streams (all of them when match is nil).
func (s *Server) stopStreams(match func(viewer string, st *stream) bool) {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	for v, st := range s.streams.m {
		if match == nil || match(v, st) {
			st.stop()
			delete(s.streams.m, v)
		}
	}
}

// ---------- API ----------

// segmentCount leaves out a last sliver shorter than half a second, which ffmpeg may not produce.
func segmentCount(duration float64) int {
	return int(math.Max(1, math.Ceil((duration-0.5)/segmentSeconds)))
}

func playlist(duration float64, query string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n", segmentSeconds)
	fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"segment?%s&n=init\"\n", query)
	n := segmentCount(duration)
	for i := 0; i < n; i++ {
		d := float64(segmentSeconds)
		if i == n-1 {
			d = math.Max(0.5, duration-float64(i*segmentSeconds))
		}
		fmt.Fprintf(&b, "#EXTINF:%.3f,\nsegment?%s&n=%d\n", d, query, i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// startAt tells the player where to begin, so resuming doesn't convert the opening first.
func startAt(list string, at, duration float64) string {
	if !(at > 0 && at < duration) {
		return list
	}
	return strings.Replace(list, "#EXT-X-MAP", fmt.Sprintf("#EXT-X-START:TIME-OFFSET=%.3f,PRECISE=YES\n#EXT-X-MAP", at), 1)
}

// streamRequest checks a playlist or segment request and returns what to convert.
func (s *Server) streamRequest(w http.ResponseWriter, r *http.Request, u config.User) (a streamArgs, info movieInfo, ok bool) {
	q := r.URL.Query()
	abs, demuxer, found := s.movieFile(u, q.Get("path"))
	if !found {
		jerr(w, 404, "video not found")
		return
	}
	if !canConvert() {
		jerr(w, http.StatusUnsupportedMediaType, "Install ffmpeg on the NestNAS computer to play this video.")
		return
	}
	info, err := s.probe(r.Context(), abs, demuxer)
	if err != nil || info.Video == "" || info.Duration <= 0 {
		jerr(w, http.StatusUnsupportedMediaType, "This video can't be converted. Use Download.")
		return
	}
	a = streamArgs{abs: abs, demuxer: demuxer, burn: -1}
	if h, _ := strconv.Atoi(q.Get("h")); h == 480 || h == 720 || h == 1080 {
		a.height = h
	}
	if n, _ := strconv.Atoi(q.Get("a")); n > 0 && n < len(info.Audio) {
		a.audio = n
	}
	if a.audio < len(info.Channels) {
		a.channels = max(info.Channels[a.audio], 1)
	}
	if info.HDR != "" && canToneMap(ffTool("ffmpeg")) {
		a.hdr = info.HDR
	}
	for _, sub := range info.Subs {
		if sub.ID == "b:"+q.Get("s") {
			a.burn, _ = strconv.Atoi(q.Get("s"))
		}
	}
	return a, info, true
}

func (s *Server) movieHLS(w http.ResponseWriter, r *http.Request, u config.User) {
	_, info, ok := s.streamRequest(w, r, u)
	if !ok {
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/vnd.apple.mpegurl")
	h.Set("Cache-Control", "no-store")
	at, _ := strconv.ParseFloat(r.URL.Query().Get("t"), 64)
	_, _ = io.WriteString(w, startAt(playlist(info.Duration, movieQuery(r.URL.Query())), at, info.Duration))
}

func (s *Server) movieSegment(w http.ResponseWriter, r *http.Request, u config.User) {
	a, info, ok := s.streamRequest(w, r, u)
	if !ok {
		return
	}
	q := r.URL.Query()
	n := -1 // the header
	if v := q.Get("n"); v != "init" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 0 || n >= segmentCount(info.Duration) {
			jerr(w, 404, "no such part")
			return
		}
	}
	viewer := u.Name + "|" + q.Get("v")
	key := fmt.Sprintf("%s|%d|%d|%d", a.abs, a.height, a.audio, a.burn)
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	st, err := s.streamFor(viewer, key, a, n)
	if errors.Is(err, errBusy) {
		jerr(w, http.StatusServiceUnavailable, errBusy.Error())
		return
	}
	if err != nil {
		jerr(w, 500, "Couldn't start converting this video.")
		return
	}
	b := st.get(ctx, n)
	if b == nil && st.replaced() { // the viewer switched or left while this part was being made
		jerr(w, http.StatusConflict, "This video was restarted.")
		return
	}
	if b == nil {
		jerr(w, 500, "Couldn't convert this video.")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "video/mp4")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

// movieStop ends the viewer's conversion when the player is closed.
func (s *Server) movieStop(w http.ResponseWriter, r *http.Request, u config.User) {
	var d struct {
		V string `json:"v"`
	}
	if r.Method != http.MethodPost || !readJSON(w, r, &d) {
		return
	}
	s.stopStreams(func(viewer string, _ *stream) bool { return viewer == u.Name+"|"+d.V })
	jsonOut(w, 200, map[string]bool{"ok": true})
}
