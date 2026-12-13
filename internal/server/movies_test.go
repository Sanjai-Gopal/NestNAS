package server

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMovieTitle(t *testing.T) {
	for name, want := range map[string]struct {
		title string
		year  int
	}{
		"The.Matrix.1999.1080p.BluRay.x264.mkv": {"The Matrix", 1999},
		"Up (2009).mp4":                         {"Up", 2009},
		"Blade_Runner_2049_2017_2160p.mkv":      {"Blade Runner 2049", 2017},
		"1917.mkv":                              {"1917", 0},
		"Film.2020.HDR.2160p.mkv":               {"Film", 2020},
		"home video.avi":                        {"home video", 0},
	} {
		title, year := movieTitle(name)
		if title != want.title || year != want.year {
			t.Errorf("movieTitle(%q) = %q, %d; want %q, %d", name, title, year, want.title, want.year)
		}
	}
}

func TestMovieEpisode(t *testing.T) {
	for rel, want := range map[string]episode{
		"From.S04E01.The.Arrival.1080p.WEB-DL.mkv": {"From", 4, 1, "The Arrival"},
		"Show (2019) - 2x05.mp4":                   {"Show", 2, 5, ""},
		"Dark/Season 2/S02E03.mkv":                 {"Dark", 2, 3, ""},
		"The.Office.s01e02.720p.mkv":               {"The Office", 1, 2, ""},
	} {
		if got, ok := movieEpisode(rel); !ok || got != want {
			t.Errorf("movieEpisode(%q) = %+v, %v; want %+v", rel, got, ok, want)
		}
	}
	for _, rel := range []string{"Up (2009).mp4", "Clip 1920x1080.mp4", "S01E01.mkv"} {
		if got, ok := movieEpisode(rel); ok {
			t.Errorf("movieEpisode(%q) = %+v, want no episode", rel, got)
		}
	}
	lib := []movie{{Path: "a", Show: "X", Season: 1, Episode: 1}, {Path: "a2", Show: "X", Season: 1, Episode: 1},
		{Path: "b", Show: "X", Season: 2, Episode: 1}, {Path: "c", Show: "Y", Season: 1, Episode: 1}}
	if n := nextEpisode(lib, "a"); n == nil || n.Path != "b" {
		t.Errorf("next after a: %+v", n)
	}
	if n := nextEpisode(lib, "b"); n != nil {
		t.Errorf("the last episode has no next, got %+v", n)
	}
}

func TestToVTT(t *testing.T) {
	got := string(toVTT([]byte("\ufeff1\r\n00:00:01,500 --> 00:00:02,000\r\nHi, you\r\n")))
	if want := "WEBVTT\n\n1\n00:00:01.500 --> 00:00:02.000\nHi, you\n"; got != want {
		t.Errorf("srt: got %q", got)
	}
	if got := string(toVTT([]byte("WEBVTT\n\nx"))); got != "WEBVTT\n\nx" {
		t.Errorf("vtt must pass through, got %q", got)
	}
	if got := string(toVTT([]byte("caf\xe9"))); !strings.HasSuffix(got, "café") {
		t.Errorf("Latin-1 file: got %q", got)
	}
}

func TestSidecarSubs(t *testing.T) {
	dir := t.TempDir()
	write := func(p string) {
		p = filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"Film.mkv", "Film.srt", "Film.en.ass", "English.srt", "notes.txt", "Subs/French.srt"} {
		write(p)
	}
	film := filepath.Join(dir, "Film.mkv")
	got := sidecarSubs(film)
	want := []string{"English.srt", "Film.en.ass", "Film.srt", "Subs/French.srt"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("only video in its folder: got %v want %v", got, want)
	}
	write("Other.mkv") // now only files named after the video belong to it
	got = sidecarSubs(film)
	if want = []string{"Film.en.ass", "Film.srt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("shared folder: got %v want %v", got, want)
	}
	if label, lang := subLabel(film, "Film.en.ass"); label != "en" || lang != "en" {
		t.Errorf("label %q lang %q", label, lang)
	}
}

func TestParseProbe(t *testing.T) {
	info, err := parseProbe([]byte(`{"format":{"duration":"12.5"},"streams":[
		{"codec_type":"video","codec_name":"mjpeg","disposition":{"attached_pic":1}},
		{"codec_type":"video","codec_name":"hevc","width":1920,"height":800,"pix_fmt":"yuv420p10le"},
		{"codec_type":"audio","codec_name":"dts","channels":6,"tags":{"language":"eng"}},
		{"codec_type":"audio","codec_name":"aac","channels":2},
		{"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","tags":{"language":"fre"}},
		{"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng","title":"SDH"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if info.Video != "hevc" || !info.TenBit || info.Duration != 12.5 || info.Height != 800 || info.AudioIn != "dts" {
		t.Errorf("video: %+v", info)
	}
	if len(info.Audio) != 2 || info.Audio[0].Label != "eng, 5.1" || info.Audio[1].Label != "Track 2" {
		t.Errorf("audio: %+v", info.Audio)
	}
	want := []movieTrack{{"b:0", "fre", "fre"}, {"s:1", "SDH (eng)", "eng"}}
	if !reflect.DeepEqual(info.Subs, want) {
		t.Errorf("subtitles: %+v", info.Subs)
	}
}

func TestProbeDurationIgnoresSubtitles(t *testing.T) {
	info, err := parseProbe([]byte(`{"format":{"duration":"90.0"},"streams":[
		{"codec_type":"video","codec_name":"h264","tags":{"DURATION":"00:00:40.006000000"}},
		{"codec_type":"audio","codec_name":"aac","tags":{"DURATION-eng":"00:00:41.500000000"}},
		{"codec_type":"subtitle","codec_name":"subrip","tags":{"DURATION":"00:01:30.000000000"}}]}`))
	if err != nil || info.Duration != 41.5 {
		t.Errorf("duration %v, %v; want 41.5", info.Duration, err)
	}
	if info, _ = parseProbe([]byte(`{"format":{"duration":"90.0"},"streams":[{"codec_type":"video","codec_name":"h264"}]}`)); info.Duration != 90 {
		t.Errorf("unknown track length: %v, want the file's", info.Duration)
	}
}

func TestSplitFragments(t *testing.T) {
	box := func(kind, body string) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(8+len(body)))
		return append(append(b, kind...), body...)
	}
	in := bytes.Join([][]byte{box("ftyp", "a"), box("moov", "b"), box("moof", "1"), box("mdat", "one"),
		box("moof", "2"), box("mdat", "two"), box("mfra", "end")}, nil)
	var init []byte
	var frags [][]byte
	err := splitFragments(bytes.NewReader(in),
		func(b []byte) bool { init = b; return true },
		func(b []byte) bool { frags = append(frags, b); return true })
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(init, append(box("ftyp", "a"), box("moov", "b")...)) {
		t.Errorf("header: %q", init)
	}
	if len(frags) != 2 || !bytes.Equal(frags[1], append(box("moof", "2"), box("mdat", "two")...)) {
		t.Errorf("fragments: %q", frags)
	}
	if err := splitFragments(bytes.NewReader([]byte{0, 0, 0, 2, 'b', 'a', 'd', '!'}), nil, nil); err == nil {
		t.Error("a box smaller than its header must be rejected")
	}
}

func TestPlaylist(t *testing.T) {
	p := playlist(13, "path=x")
	for _, want := range []string{"#EXT-X-MAP:URI=\"segment?path=x&n=init\"", "segment?path=x&n=2\n", "#EXTINF:1.000,", "#EXT-X-ENDLIST"} {
		if !strings.Contains(p, want) {
			t.Errorf("playlist is missing %q:\n%s", want, p)
		}
	}
	for duration, want := range map[float64]int{0.2: 1, 6: 1, 12.3: 2, 13: 3} {
		if got := segmentCount(duration); got != want {
			t.Errorf("segmentCount(%v) = %d, want %d", duration, got, want)
		}
	}
}

func TestWatchPosition(t *testing.T) {
	s := &Server{home: t.TempDir()}
	s.setWatch("ann", "/Movies/a.mkv", 600, 1000)
	s.setWatch("ann", "/Movies/b.mkv", 10, 1000)  // barely started
	s.setWatch("ann", "/Movies/c.mkv", 990, 1000) // finished
	got := s.watched("ann")
	if got["/Movies/a.mkv"].Pos != 600 || got["/Movies/b.mkv"].Pos != 0 || !got["/Movies/c.mkv"].Done || got["/Movies/c.mkv"].Pos != 0 {
		t.Errorf("positions: %+v", got)
	}
	s.moveWatch("ann", "/Movies", "/Films")
	again := &Server{home: s.home} // read back from disk
	if again.watched("ann")["/Films/a.mkv"].Pos != 600 || len(again.watched("bob")) != 0 {
		t.Errorf("after move: %+v", again.watched("ann"))
	}
	s.markWatched("ann", "/Films/b.mkv", true)
	s.markWatched("ann", "/Films/a.mkv", false)
	if got := s.watched("ann"); !got["/Films/b.mkv"].Done || got["/Films/a.mkv"] != (watch{}) {
		t.Errorf("marked by hand: %+v", got)
	}
	s.forgetWatch("ann")
	if len((&Server{home: s.home}).watched("ann")) != 0 {
		t.Error("a deleted user's positions must go")
	}
}

func TestPlaylistStartAt(t *testing.T) {
	list := playlist(60, "path=x")
	if got := startAt(list, 30, 60); !strings.Contains(got, "#EXT-X-START:TIME-OFFSET=30.000,PRECISE=YES\n#EXT-X-MAP") {
		t.Errorf("start missing:\n%s", got)
	}
	for _, at := range []float64{0, -1, 60, math.NaN()} {
		if startAt(list, at, 60) != list {
			t.Errorf("start %v should be ignored", at)
		}
	}
}

func TestFixStartTimes(t *testing.T) {
	box := func(kind string, body ...byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(8+len(body)))
		return append(append(b, kind...), body...)
	}
	tfdt := func(at int64) []byte {
		return box("tfdt", binary.BigEndian.AppendUint64([]byte{1, 0, 0, 0}, uint64(at))...)
	}
	moof := func(a, b int64) []byte {
		return box("moof", append(box("traf", tfdt(a)...), box("traf", tfdt(b)...)...)...)
	}
	got := moof(0, -1024)
	fixStartTimes(got)
	if !bytes.Equal(got, moof(0, 0)) {
		t.Errorf("negative start not fixed: %x", got)
	}
	got = moof(144144, 284672)
	fixStartTimes(got)
	if !bytes.Equal(got, moof(144144, 284672)) {
		t.Errorf("good start changed: %x", got)
	}
}
