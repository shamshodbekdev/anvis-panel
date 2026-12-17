package qr

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The error-correction codewords of "HELLO WORLD" (alphanumeric, version 1-M), the
// example every QR tutorial works through.
func TestReedSolomon(t *testing.T) {
	data := []byte{0x20, 0x5B, 0x0B, 0x78, 0xD1, 0x72, 0xDC, 0x4D, 0x43, 0x40, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11}
	want := []byte{0xC4, 0x23, 0x27, 0x77, 0xEB, 0xD7, 0xE7, 0xE2, 0x5D, 0x17}
	if got := remainder(data, generator(10)); !bytes.Equal(got, want) {
		t.Fatalf("% X", got)
	}
}

// Codeword totals the standard lists for each version.
func TestCapacity(t *testing.T) {
	total := []int{0, 26, 44, 70, 100, 134, 172, 196, 242, 292, 346, 404, 466, 532, 581, 655, 733, 815, 901, 991, 1085}
	dataM := []int{0, 16, 28, 44, 64, 86, 108, 124, 154, 182, 216, 254, 290, 334, 365, 415, 453, 507, 563, 627, 669}
	for v := 1; v <= 20; v++ {
		if rawCodewords(v) != total[v] || dataCodewords(v) != dataM[v] {
			t.Errorf("v%d: %d/%d", v, rawCodewords(v), dataCodewords(v))
		}
	}
	if _, err := Encode(make([]byte, 667)); err != ErrTooLong {
		t.Error("667 bytes drawn")
	}
	if c, err := Encode(make([]byte, 666)); err != nil || c.Version != 20 {
		t.Error(err)
	}
}

func TestStructure(t *testing.T) {
	for _, n := range []int{0, 1, 14, 100, 300} {
		c, err := Encode(bytes.Repeat([]byte("a"), n))
		if err != nil {
			t.Fatal(err)
		}
		if c.Size != 4*c.Version+17 || len(c.Modules) != c.Size {
			t.Fatalf("%d bytes: v%d size %d", n, c.Version, c.Size)
		}
		// the three finders: dark ring, light ring, dark 3×3 centre
		for _, o := range [][2]int{{0, 0}, {c.Size - 7, 0}, {0, c.Size - 7}} {
			for y := 0; y < 7; y++ {
				for x := 0; x < 7; x++ {
					d := max(abs(x-3), abs(y-3))
					if c.Modules[o[1]+y][o[0]+x] != (d != 2) {
						t.Fatalf("v%d finder at %v broken", c.Version, o)
					}
				}
			}
		}
		for i := 8; i < c.Size-8; i++ { // timing
			if c.Modules[6][i] != (i%2 == 0) || c.Modules[i][6] != (i%2 == 0) {
				t.Fatalf("v%d timing broken at %d", c.Version, i)
			}
		}
		if !c.Modules[c.Size-8][8] {
			t.Fatalf("v%d: no dark module", c.Version)
		}
	}
}

// With QR_PNG_DIR set, writes pictures of symbols of every version with what they hold,
// for a real decoder to read (CI: zbarimg). The proof that the codes scan.
func TestWriteForDecoder(t *testing.T) {
	dir := os.Getenv("QR_PNG_DIR")
	if dir == "" {
		t.Skip("QR_PNG_DIR not set")
	}
	var want []string
	for v := 1; v <= 20; v++ {
		n := dataCodewords(v) - 3 // the largest content of this version
		if v >= 10 {
			n--
		}
		text := strings.Repeat(fmt.Sprintf("v%02d-otpauth://totp/AnvisPanel:uxs1?secret=JBSWY3DPEHPK3PXP&", v), 20)[:n]
		c, err := Encode([]byte(text))
		if err != nil || c.Version != v {
			t.Fatalf("v%d: got v%d %v", v, c.Version, err)
		}
		writePNG(t, filepath.Join(dir, fmt.Sprintf("v%02d.png", v)), c)
		want = append(want, text)
	}
	if err := os.WriteFile(filepath.Join(dir, "want.txt"), []byte(strings.Join(want, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writePNG(t *testing.T, path string, c *Code) {
	const scale, quiet = 4, 4
	side := (c.Size + 2*quiet) * scale
	img := image.NewGray(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			mx, my := x/scale-quiet, y/scale-quiet
			dark := mx >= 0 && my >= 0 && mx < c.Size && my < c.Size && c.Modules[my][mx]
			if dark {
				img.SetGray(x, y, color.Gray{0})
			} else {
				img.SetGray(x, y, color.Gray{255})
			}
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
