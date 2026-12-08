package qr

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSizesAndLimits(t *testing.T) {
	cases := map[string]int{"": 1, "https://192.168.0.103:8443": 2, strings.Repeat("a", 100): 6, strings.Repeat("a", 213): 10}
	for text, ver := range cases {
		c, err := Encode(text)
		if err != nil || c.Version != ver || c.Size != ver*4+17 {
			t.Errorf("%d bytes: version %v, %v (want %d)", len(text), c, err, ver)
		}
	}
	if _, err := Encode(strings.Repeat("a", 214)); err != ErrTooLong {
		t.Fatal("over-long text accepted")
	}
}

func TestFinderPatterns(t *testing.T) {
	c, _ := Encode("NestNAS")
	for _, o := range [][2]int{{0, 0}, {c.Size - 7, 0}, {0, c.Size - 7}} {
		for i := 0; i < 7; i++ {
			if !c.Dark(o[0]+i, o[1]) || !c.Dark(o[0], o[1]+i) || !c.Dark(o[0]+3, o[1]+3) || c.Dark(o[0]+1, o[1]+1) {
				t.Fatalf("finder pattern at %v broken", o)
			}
		}
	}
}

// TestDecodesWithOpenCV renders codes and reads them back with an independent decoder
// (OpenCV), when python3 with cv2 is available. CI without OpenCV skips it.
func TestDecodesWithOpenCV(t *testing.T) {
	probe, _ := exec.Command("python3", "-I", "-c", "import cv2,numpy as n;print(cv2.QRCodeDetector().detectAndDecode(n.zeros((50,50),n.uint8)))").CombinedOutput()
	if len(probe) == 0 || strings.Contains(string(probe), "QUIRC") || strings.Contains(string(probe), "Error") {
		t.Skip("python3 with an OpenCV QR decoder is not available")
	}
	dir := t.TempDir()
	texts := []string{"https://192.168.0.103:8443", "http://10.0.0.5:8081", "https://100.101.102.103:8443/dav/",
		"NestNAS", strings.Repeat("0123456789abcdef", 6), "https://[fd00::1234]:8443"}
	for i, text := range texts {
		c, err := Encode(text)
		if err != nil {
			t.Fatal(err)
		}
		scale, n := 8, c.Size+8
		img := image.NewGray(image.Rect(0, 0, n*scale, n*scale))
		for y := 0; y < n*scale; y++ {
			for x := 0; x < n*scale; x++ {
				mx, my := x/scale-4, y/scale-4
				v := uint8(255)
				if mx >= 0 && my >= 0 && mx < c.Size && my < c.Size && c.Dark(mx, my) {
					v = 0
				}
				img.SetGray(x, y, color.Gray{v})
			}
		}
		p := filepath.Join(dir, string(rune('a'+i))+".png")
		f, _ := os.Create(p)
		png.Encode(f, img)
		f.Close()
		out, err := exec.Command("python3", "-I", "-c", "import cv2,sys;print(cv2.QRCodeDetector().detectAndDecode(cv2.imread(sys.argv[1]))[0],end='')", p).Output()
		if strings.Contains(string(out), "QUIRC") {
			t.Skip("this OpenCV build has no QR decoder")
		}
		if err != nil || string(out) != text {
			t.Errorf("version %d: decoded %q, want %q (%v)", c.Version, out, text, err)
		}
	}
}

func TestSVG(t *testing.T) {
	c, _ := Encode("https://192.168.0.103:8443")
	s := c.SVG()
	if !strings.HasPrefix(s, "<svg") || strings.Contains(s, "<script") || !strings.Contains(s, `viewBox="0 0 33 33"`) {
		t.Fatal(s[:80])
	}
}

// readBack undoes the encoding: reads the format bits, unmasks, reads the codewords in placement
// order, de-interleaves, checks every block's Reed-Solomon remainder and returns the data bytes.
func readBack(t *testing.T, c *Code) string {
	// format bits from the first copy (bits 0..14, same positions drawFormatBits uses)
	var pos [15][2]int
	for i := 0; i <= 5; i++ {
		pos[i] = [2]int{8, i}
	}
	pos[6], pos[7], pos[8] = [2]int{8, 7}, [2]int{8, 8}, [2]int{7, 8}
	for i := 9; i < 15; i++ {
		pos[i] = [2]int{14 - i, 8}
	}
	f := 0
	for i, p := range pos {
		if c.Dark(p[0], p[1]) {
			f |= 1 << uint(i)
		}
	}
	f ^= 0x5412
	if f>>13 != 0 { // level M = 00
		t.Fatalf("format level bits %b", f>>13)
	}
	mask := (f >> 10) & 7
	data := f >> 10
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	if rem&0x3FF != f&0x3FF {
		t.Fatalf("format BCH check failed")
	}
	// unmask a copy and read codewords
	cp := &Code{Size: c.Size, Version: c.Version, mod: grid(c.Size), isFunc: c.isFunc}
	for y := range c.mod {
		copy(cp.mod[y], c.mod[y])
	}
	cp.applyMask(mask)
	raw := make([]byte, rawModules(c.Version)/8)
	i := 0
	for right := c.Size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < c.Size; vert++ {
			for j := 0; j < 2; j++ {
				x, y := right-j, vert
				if (right+1)&2 == 0 {
					y = c.Size - 1 - vert
				}
				if !c.isFunc[y][x] && i < len(raw)*8 {
					if cp.mod[y][x] {
						raw[i>>3] |= 1 << uint(7-i&7)
					}
					i++
				}
			}
		}
	}
	// de-interleave
	ver := c.Version
	nb, ecLen := numBlocks[ver], eccPerBlock[ver]
	short := nb - len(raw)%nb
	shortLen := len(raw) / nb
	blocks := make([][]byte, nb)
	k := 0
	for i := 0; i <= shortLen; i++ {
		for j := 0; j < nb; j++ {
			if i == shortLen-ecLen && j < short {
				continue
			}
			blocks[j] = append(blocks[j], raw[k])
			k++
		}
	}
	var out []byte
	div := rsDivisor(ecLen)
	for j, b := range blocks {
		dl := len(b) - ecLen
		if got := rsRemainder(b[:dl], div); string(got) != string(b[dl:]) {
			t.Fatalf("block %d error correction mismatch", j)
		}
		out = append(out, b[:dl]...)
	}
	// parse: mode 0100, count, bytes
	bit := func(n int) bool { return (out[n>>3]>>uint(7-n&7))&1 == 1 }
	read := func(at, n int) int {
		v := 0
		for i := 0; i < n; i++ {
			v <<= 1
			if bit(at + i) {
				v |= 1
			}
		}
		return v
	}
	if read(0, 4) != 4 {
		t.Fatal("not byte mode")
	}
	cb := 8
	if ver >= 10 {
		cb = 16
	}
	n := read(4, cb)
	s := make([]byte, n)
	for i := range s {
		s[i] = byte(read(4+cb+8*i, 8))
	}
	return string(s)
}

func TestReadBack(t *testing.T) {
	for _, text := range []string{"", "NestNAS", "https://192.168.0.103:8443", "http://10.0.0.5:8081",
		strings.Repeat("x", 60), strings.Repeat("0123456789abcdef", 8), strings.Repeat("z", 213)} {
		c, err := Encode(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := readBack(t, c); got != text {
			t.Errorf("version %d: read back %q, want %q", c.Version, got, text)
		}
	}
}
