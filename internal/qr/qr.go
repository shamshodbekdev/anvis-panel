// Package qr draws QR codes (ISO/IEC 18004): byte mode, error correction level M
// (15 % of the symbol may be damaged), versions 1 to 20 (up to 666 bytes). Enough for
// the otpauth:// addresses of two-factor sign-in, which the panel shows as a picture
// built from the module grid, never from markup.
package qr

import "errors"

// ErrTooLong is returned for data beyond version 20.
var ErrTooLong = errors.New("qr: data too long")

// Code is a drawn symbol: Size×Size modules, true = dark. Row y, column x: Modules[y][x].
type Code struct {
	Version int
	Size    int
	Modules [][]bool
}

// level M per version: error-correction codewords per block, number of blocks
var levelM = [21][2]int{{}, {10, 1}, {16, 1}, {26, 1}, {18, 2}, {24, 2}, {16, 4}, {18, 4}, {22, 4}, {22, 5},
	{26, 5}, {30, 5}, {22, 8}, {22, 9}, {24, 9}, {24, 10}, {28, 10}, {28, 11}, {26, 13}, {26, 14}, {26, 16}}

// centres of the alignment patterns per version (rows and columns alike)
var alignment = [21][]int{{}, {}, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42},
	{6, 26, 46}, {6, 28, 50}, {6, 30, 54}, {6, 32, 58}, {6, 34, 62}, {6, 26, 46, 66}, {6, 26, 48, 70},
	{6, 26, 50, 74}, {6, 30, 54, 78}, {6, 30, 56, 82}, {6, 30, 58, 86}, {6, 34, 62, 90}}

// rawCodewords is how many 8-bit codewords a version holds after the function patterns.
func rawCodewords(v int) int {
	modules := (16*v+128)*v + 64
	if v >= 2 {
		n := v/7 + 2
		modules -= (25*n-10)*n - 55
		if v >= 7 {
			modules -= 36 // the two version-information blocks
		}
	}
	return modules / 8
}

// dataCodewords is the data capacity of a version at level M.
func dataCodewords(v int) int { return rawCodewords(v) - levelM[v][0]*levelM[v][1] }

// Encode draws data in the smallest version it fits.
func Encode(data []byte) (*Code, error) {
	v := 1
	for ; v <= 20; v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*len(data) <= 8*dataCodewords(v) {
			break
		}
	}
	if v > 20 {
		return nil, ErrTooLong
	}
	c := &Code{Version: v, Size: 4*v + 17}
	cw := addErrorCorrection(v, bitstream(v, data))
	m := newMatrix(c.Size)
	m.drawFunctionPatterns(v)
	m.drawCodewords(cw)
	best, bestScore := 0, -1
	for mask := 0; mask < 8; mask++ {
		m.applyMask(mask)
		m.drawFormat(mask)
		if s := m.penalty(); bestScore < 0 || s < bestScore {
			best, bestScore = mask, s
		}
		m.applyMask(mask) // XOR again: undone
	}
	m.applyMask(best)
	m.drawFormat(best)
	c.Modules = m.dark
	return c, nil
}

// bitstream is the data codewords: byte mode, count, data, terminator, padding.
func bitstream(v int, data []byte) []byte {
	var bits []bool
	put := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, val>>i&1 == 1)
		}
	}
	countBits := 8
	if v >= 10 {
		countBits = 16
	}
	put(0b0100, 4)
	put(len(data), countBits)
	for _, b := range data {
		put(int(b), 8)
	}
	capBits := 8 * dataCodewords(v)
	put(0, min(4, capBits-len(bits)))
	put(0, (8-len(bits)%8)%8)
	out := make([]byte, 0, capBits/8)
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			if bits[i+j] {
				b |= 0x80 >> j
			}
		}
		out = append(out, b)
	}
	for pad := byte(0xEC); len(out) < capBits/8; pad ^= 0xEC ^ 0x11 {
		out = append(out, pad)
	}
	return out
}

// addErrorCorrection splits the data into blocks, adds each block's Reed-Solomon
// codewords and interleaves them as the symbol stores them.
func addErrorCorrection(v int, data []byte) []byte {
	eccLen, blocks := levelM[v][0], levelM[v][1]
	raw := rawCodewords(v)
	short := blocks - raw%blocks // blocks one data codeword shorter than the rest
	shortLen := raw/blocks - eccLen
	gen := generator(eccLen)
	type block struct{ data, ecc []byte }
	bs := make([]block, blocks)
	k := 0
	for i := range bs {
		n := shortLen
		if i >= short {
			n++
		}
		bs[i] = block{data[k : k+n], remainder(data[k:k+n], gen)}
		k += n
	}
	out := make([]byte, 0, raw)
	for i := 0; i <= shortLen; i++ {
		for _, b := range bs {
			if i < len(b.data) {
				out = append(out, b.data[i])
			}
		}
	}
	for i := 0; i < eccLen; i++ {
		for _, b := range bs {
			out = append(out, b.ecc[i])
		}
	}
	return out
}

// ---- Reed-Solomon over GF(2^8) with the polynomial x^8+x^4+x^3+x^2+1 -------------------

func gfMul(a, b byte) byte {
	var p byte
	for b != 0 {
		if b&1 != 0 {
			p ^= a
		}
		carry := a & 0x80
		a <<= 1
		if carry != 0 {
			a ^= 0x1D
		}
		b >>= 1
	}
	return p
}

// generator returns the coefficients (highest first, the leading 1 left out) of
// (x - a^0)(x - a^1)…(x - a^(n-1)).
func generator(n int) []byte {
	g := []byte{1}
	root := byte(1)
	for i := 0; i < n; i++ {
		next := make([]byte, len(g)+1)
		for j, c := range g {
			next[j] ^= c
			next[j+1] ^= gfMul(c, root)
		}
		g = next
		root = gfMul(root, 2)
	}
	return g[1:]
}

// remainder is data·x^n mod the generator: the block's error-correction codewords.
func remainder(data, gen []byte) []byte {
	r := make([]byte, len(gen))
	for _, b := range data {
		f := b ^ r[0]
		copy(r, r[1:])
		r[len(r)-1] = 0
		for i, g := range gen {
			r[i] ^= gfMul(g, f)
		}
	}
	return r
}

// ---- the module grid ------------------------------------------------------------------

type matrix struct {
	size     int
	dark     [][]bool
	function [][]bool // finder, timing, alignment, format and version modules: never masked
}

func newMatrix(size int) *matrix {
	m := &matrix{size: size, dark: make([][]bool, size), function: make([][]bool, size)}
	for y := range m.dark {
		m.dark[y], m.function[y] = make([]bool, size), make([]bool, size)
	}
	return m
}

func (m *matrix) set(x, y int, dark bool) { m.dark[y][x], m.function[y][x] = dark, true }

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

func (m *matrix) drawFunctionPatterns(v int) {
	for i := 0; i < m.size; i++ { // timing patterns
		m.set(6, i, i%2 == 0)
		m.set(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {m.size - 4, 3}, {3, m.size - 4}} { // finders and separators
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := c[0]+dx, c[1]+dy
				if x >= 0 && x < m.size && y >= 0 && y < m.size {
					d := max(abs(dx), abs(dy))
					m.set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	pos := alignment[v]
	for i, cy := range pos {
		for j, cx := range pos {
			if (i == 0 && j == 0) || (i == 0 && j == len(pos)-1) || (i == len(pos)-1 && j == 0) {
				continue // where the finders are
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					m.set(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	m.drawFormat(0) // reserves the format areas; drawn again with the chosen mask
	if v >= 7 {
		rem := v
		for i := 0; i < 12; i++ {
			rem = rem<<1 ^ (rem>>11)*0x1F25
		}
		bits := v<<12 | rem
		for i := 0; i < 18; i++ {
			dark := bits>>i&1 == 1
			a, b := m.size-11+i%3, i/3
			m.set(a, b, dark)
			m.set(b, a, dark)
		}
	}
}

// drawFormat writes the level (M = 00) and mask, BCH-protected, in both copies.
func (m *matrix) drawFormat(mask int) {
	data := 0b00<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = rem<<1 ^ (rem>>9)*0x537
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return bits>>i&1 == 1 }
	for i := 0; i <= 5; i++ {
		m.set(8, i, bit(i))
	}
	m.set(8, 7, bit(6))
	m.set(8, 8, bit(7))
	m.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		m.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		m.set(m.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		m.set(8, m.size-15+i, bit(i))
	}
	m.set(8, m.size-8, true) // the dark module
}

// drawCodewords fills the free modules in the zigzag order: two-column strips from the
// right, upwards and downwards in turn, stepping over the vertical timing pattern.
func (m *matrix) drawCodewords(cw []byte) {
	i := 0
	for right := m.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		upward := (right+1)&2 == 0
		for vert := 0; vert < m.size; vert++ {
			y := vert
			if upward {
				y = m.size - 1 - vert
			}
			for j := 0; j < 2; j++ {
				x := right - j
				if !m.function[y][x] && i < len(cw)*8 {
					m.dark[y][x] = cw[i>>3]>>(7-i&7)&1 == 1
					i++
				}
			}
		}
	}
}

func (m *matrix) applyMask(mask int) {
	for y := 0; y < m.size; y++ {
		for x := 0; x < m.size; x++ {
			var flip bool
			switch mask {
			case 0:
				flip = (x+y)%2 == 0
			case 1:
				flip = y%2 == 0
			case 2:
				flip = x%3 == 0
			case 3:
				flip = (x+y)%3 == 0
			case 4:
				flip = (x/3+y/2)%2 == 0
			case 5:
				flip = x*y%2+x*y%3 == 0
			case 6:
				flip = (x*y%2+x*y%3)%2 == 0
			case 7:
				flip = ((x+y)%2+x*y%3)%2 == 0
			}
			if flip && !m.function[y][x] {
				m.dark[y][x] = !m.dark[y][x]
			}
		}
	}
}

// penalty scores a masked symbol by the standard's four rules; the lowest wins.
func (m *matrix) penalty() int {
	n := m.size
	at := func(x, y int, vertical bool) bool {
		if vertical {
			return m.dark[x][y]
		}
		return m.dark[y][x]
	}
	score := 0
	for _, vertical := range []bool{false, true} {
		for y := 0; y < n; y++ {
			run := 1
			for x := 1; x <= n; x++ {
				if x < n && at(x, y, vertical) == at(x-1, y, vertical) {
					run++
					continue
				}
				if run >= 5 { // rule 1: runs of five or more of one colour
					score += 3 + run - 5
				}
				run = 1
			}
			// rule 3: 1:1:3:1:1 finder-like patterns with four light modules on a side
			for x := 0; x+6 < n; x++ {
				if !(at(x, y, vertical) && !at(x+1, y, vertical) && at(x+2, y, vertical) && at(x+3, y, vertical) &&
					at(x+4, y, vertical) && !at(x+5, y, vertical) && at(x+6, y, vertical)) {
					continue
				}
				light := func(from, to int) bool {
					for i := from; i < to; i++ {
						if i >= 0 && i < n && at(i, y, vertical) {
							return false
						}
					}
					return true
				}
				if light(x-4, x) || light(x+7, x+11) {
					score += 40
				}
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if m.dark[y][x] {
				dark++
			}
			// rule 2: 2×2 blocks of one colour
			if x+1 < n && y+1 < n {
				c := m.dark[y][x]
				if m.dark[y][x+1] == c && m.dark[y+1][x] == c && m.dark[y+1][x+1] == c {
					score += 3
				}
			}
		}
	}
	// rule 4: how far the dark share is from half, in steps of 5 %
	total := n * n
	k := (abs(dark*20-total*10) + total - 1) / total
	return score + max(0, k-1)*10
}
