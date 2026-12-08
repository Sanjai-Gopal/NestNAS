// Package qr makes QR codes (byte mode, error correction level M, versions 1 to 10, up to
// 213 bytes), so phones can scan NestNAS addresses instead of typing them. Standard library only.
//
// It follows ISO/IEC 18004: Reed-Solomon error correction over GF(256), the standard function
// patterns, zigzag data placement, and the mask with the lowest penalty score.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// Code is a square grid of modules; true is dark.
type Code struct {
	Size    int
	Version int
	mod     [][]bool
	isFunc  [][]bool
}

// Dark reports whether the module at column x, row y is dark.
func (c *Code) Dark(x, y int) bool { return c.mod[y][x] }

// ErrTooLong is returned when the text doesn't fit in the largest supported version.
var ErrTooLong = errors.New("text too long for a QR code")

// Level M tables for versions 1..10 (index 0 unused).
var (
	eccPerBlock = [11]int{0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26}
	numBlocks   = [11]int{0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5}
	alignPos    = [11][]int{nil, nil, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50}}
)

const maxVersion = 10

func rawModules(ver int) int {
	n := (16*ver+128)*ver + 64
	if ver >= 2 {
		a := ver/7 + 2
		n -= (25*a-10)*a - 55
		if ver >= 7 {
			n -= 36
		}
	}
	return n
}

func dataCodewords(ver int) int { return rawModules(ver)/8 - eccPerBlock[ver]*numBlocks[ver] }

// Encode makes the smallest QR code that holds text.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	ver := 0
	for v := 1; v <= maxVersion; v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*len(data) <= dataCodewords(v)*8 {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, ErrTooLong
	}
	// Bit stream: mode 0100 (byte), character count, data, terminator, padding.
	var bits []bool
	put := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (v>>uint(i))&1 == 1)
		}
	}
	put(4, 4)
	if ver >= 10 {
		put(len(data), 16)
	} else {
		put(len(data), 8)
	}
	for _, b := range data {
		put(int(b), 8)
	}
	capBits := dataCodewords(ver) * 8
	for i := 0; i < 4 && len(bits) < capBits; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	for pad := 0xEC; len(bits) < capBits; pad ^= 0xEC ^ 0x11 {
		put(pad, 8)
	}
	cw := make([]byte, len(bits)/8)
	for i, b := range bits {
		if b {
			cw[i>>3] |= 1 << uint(7-i&7)
		}
	}

	c := &Code{Version: ver, Size: ver*4 + 17}
	c.mod = grid(c.Size)
	c.isFunc = grid(c.Size)
	c.drawFunctionPatterns()
	c.drawCodewords(addECCAndInterleave(cw, ver))

	best, bestScore := 0, -1
	for m := 0; m < 8; m++ {
		c.applyMask(m)
		c.drawFormatBits(m)
		if s := c.penalty(); bestScore < 0 || s < bestScore {
			best, bestScore = m, s
		}
		c.applyMask(m) // undo (XOR)
	}
	c.applyMask(best)
	c.drawFormatBits(best)
	return c, nil
}

func grid(n int) [][]bool {
	g := make([][]bool, n)
	for i := range g {
		g[i] = make([]bool, n)
	}
	return g
}

func (c *Code) setFunc(x, y int, dark bool) {
	c.mod[y][x] = dark
	c.isFunc[y][x] = true
}

func (c *Code) drawFunctionPatterns() {
	for i := 0; i < c.Size; i++ { // timing patterns
		c.setFunc(6, i, i%2 == 0)
		c.setFunc(i, 6, i%2 == 0)
	}
	c.drawFinder(3, 3)
	c.drawFinder(c.Size-4, 3)
	c.drawFinder(3, c.Size-4)
	pos := alignPos[c.Version]
	last := len(pos) - 1
	for i := range pos {
		for j := range pos {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue // corners with finder patterns
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.setFunc(pos[i]+dx, pos[j]+dy, maxAbs(dx, dy) != 1)
				}
			}
		}
	}
	c.drawFormatBits(0) // reserve the area; redrawn with the real mask
	if c.Version >= 7 {
		rem := c.Version
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := c.Version<<12 | rem
		for i := 0; i < 18; i++ {
			dark := (bits>>uint(i))&1 == 1
			a, b := c.Size-11+i%3, i/3
			c.setFunc(a, b, dark)
			c.setFunc(b, a, dark)
		}
	}
}

func (c *Code) drawFinder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x >= 0 && x < c.Size && y >= 0 && y < c.Size {
				d := maxAbs(dx, dy)
				c.setFunc(x, y, d != 2 && d != 4)
			}
		}
	}
}

func maxAbs(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	if a > b {
		return a
	}
	return b
}

// drawFormatBits writes level M (bits 00) and the mask number, twice, plus the dark module.
func (c *Code) drawFormatBits(mask int) {
	data := 0<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>uint(i))&1 == 1 }
	for i := 0; i <= 5; i++ {
		c.setFunc(8, i, bit(i))
	}
	c.setFunc(8, 7, bit(6))
	c.setFunc(8, 8, bit(7))
	c.setFunc(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.setFunc(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		c.setFunc(c.Size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.setFunc(8, c.Size-15+i, bit(i))
	}
	c.setFunc(8, c.Size-8, true)
}

func (c *Code) drawCodewords(data []byte) {
	i := 0
	for right := c.Size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5 // skip the vertical timing column
		}
		for vert := 0; vert < c.Size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = c.Size - 1 - vert // upward
				}
				if !c.isFunc[y][x] && i < len(data)*8 {
					c.mod[y][x] = (data[i>>3]>>uint(7-i&7))&1 == 1
					i++
				}
			}
		}
	}
}

func (c *Code) applyMask(m int) {
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.isFunc[y][x] {
				continue
			}
			var inv bool
			switch m {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv {
				c.mod[y][x] = !c.mod[y][x]
			}
		}
	}
}

// penalty scores how hard the code is to scan (ISO 18004 section 8.8.2); lower is better.
func (c *Code) penalty() int {
	n, score := c.Size, 0
	at := func(x, y int, row bool) bool {
		if row {
			return c.mod[y][x]
		}
		return c.mod[x][y]
	}
	for _, row := range []bool{true, false} {
		for a := 0; a < n; a++ {
			run := 1
			for b := 1; b <= n; b++ {
				if b < n && at(b, a, row) == at(b-1, a, row) {
					run++
					continue
				}
				if run >= 5 {
					score += 3 + run - 5
				}
				run = 1
			}
			// finder-like pattern 1:1:3:1:1 with four light modules on one side
			for b := 0; b+11 <= n+4; b++ {
				get := func(k int) bool {
					p := b + k - 4
					if p < 0 || p >= n {
						return false
					}
					return at(p, a, row)
				}
				pat := []bool{true, false, true, true, true, false, true}
				match := func(off int) bool {
					for k, v := range pat {
						if get(off+k) != v {
							return false
						}
					}
					return true
				}
				light := func(from int) bool {
					for k := 0; k < 4; k++ {
						if get(from + k) {
							return false
						}
					}
					return true
				}
				if match(4) && (light(0) || light(11)) {
					score += 40
				}
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if c.mod[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				v := c.mod[y][x]
				if c.mod[y][x+1] == v && c.mod[y+1][x] == v && c.mod[y+1][x+1] == v {
					score += 3
				}
			}
		}
	}
	total := n * n
	k := 0
	for (dark*20 < (9-k)*total) || (dark*20 > (11+k)*total) {
		k++
	}
	return score + k*10
}

// ---------- Reed-Solomon error correction ----------

func gfMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>uint(i))&1) * int(x)
	}
	return byte(z)
}

func rsDivisor(degree int) []byte {
	r := make([]byte, degree)
	r[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			r[j] = gfMul(r[j], root)
			if j+1 < degree {
				r[j] ^= r[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return r
}

func rsRemainder(data, div []byte) []byte {
	r := make([]byte, len(div))
	for _, b := range data {
		f := b ^ r[0]
		copy(r, r[1:])
		r[len(r)-1] = 0
		for i := range r {
			r[i] ^= gfMul(div[i], f)
		}
	}
	return r
}

func addECCAndInterleave(data []byte, ver int) []byte {
	nb, ecLen := numBlocks[ver], eccPerBlock[ver]
	raw := rawModules(ver) / 8
	short := nb - raw%nb
	shortLen := raw / nb
	div := rsDivisor(ecLen)
	var blocks [][]byte
	k := 0
	for i := 0; i < nb; i++ {
		n := shortLen - ecLen
		if i >= short {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(dat, div)
		if i < short {
			dat = append(dat, 0) // placeholder, skipped when interleaving
		}
		blocks = append(blocks, append(dat, ecc...))
	}
	var out []byte
	for i := range blocks[0] {
		for j, b := range blocks {
			if i != shortLen-ecLen || j >= short {
				out = append(out, b[i])
			}
		}
	}
	return out
}

// ---------- output ----------

// SVG draws the code with a 4-module quiet zone, black on white, scaled by the viewer.
func (c *Code) SVG() string {
	n := c.Size + 8
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.mod[y][x] {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+4, y+4)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}
