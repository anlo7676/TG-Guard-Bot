package rules

import (
	"encoding/binary"
	"image"
	"image/color"
)

const avatarGrid = 32
const avatarSignatureSize = 5 + avatarGrid*avatarGrid*3

func avatarSignature(im image.Image) []byte {
	b := im.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < avatarGrid || h < avatarGrid {
		return nil
	}
	sig := make([]byte, avatarSignatureSize)
	sig[0] = 1
	binary.BigEndian.PutUint16(sig[1:3], uint16(w))
	binary.BigEndian.PutUint16(sig[3:5], uint16(h))
	pos := 5
	for gy := 0; gy < avatarGrid; gy++ {
		for gx := 0; gx < avatarGrid; gx++ {
			var sums [3]int
			x0, x1 := gx*w/avatarGrid, (gx+1)*w/avatarGrid
			y0, y1 := gy*h/avatarGrid, (gy+1)*h/avatarGrid
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					c := color.NRGBAModel.Convert(im.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
					// Compare visible pixels on a white background; never raw file bytes.
					for i, v := range []uint8{c.R, c.G, c.B} {
						sums[i] += (int(v)*int(c.A) + 255*(255-int(c.A)) + 127) / 255
					}
				}
			}
			n := (x1 - x0) * (y1 - y0)
			for _, sum := range sums {
				sig[pos] = byte((sum + n/2) / n)
				pos++
			}
		}
	}
	return sig
}

func validAvatarSignature(sig []byte) bool {
	if len(sig) != avatarSignatureSize || sig[0] != 1 {
		return false
	}
	w, h := int(binary.BigEndian.Uint16(sig[1:3])), int(binary.BigEndian.Uint16(sig[3:5]))
	if w < avatarGrid || h < avatarGrid || w > 2048 || h > 2048 {
		return false
	}
	// Generic blank/low-contrast icons must never become fuzzy ban templates.
	var sum, squares int64
	low, high := 255, 0
	for i := 5; i < len(sig); i += 3 {
		v := (int(sig[i]) + int(sig[i+1]) + int(sig[i+2])) / 3
		sum += int64(v)
		squares += int64(v * v)
		low = min(low, v)
		high = max(high, v)
	}
	n := int64(avatarGrid * avatarGrid)
	return high-low >= 48 && squares*n-sum*sum >= 16*16*n*n
}

// SimilarAvatar accepts very small spatial colour errors only. It does not
// recognize the same face/object, nor accept large crops or layout changes.
func SimilarAvatar(a, b []byte) bool {
	if !validAvatarSignature(a) || !validAvatarSignature(b) {
		return false
	}
	aw, ah := int(binary.BigEndian.Uint16(a[1:3])), int(binary.BigEndian.Uint16(a[3:5]))
	bw, bh := int(binary.BigEndian.Uint16(b[1:3])), int(binary.BigEndian.Uint16(b[3:5]))
	x, y := aw*bh, bw*ah
	if absAvatar(x-y)*100 > max(x, y) {
		return false
	}
	var absolute, squares, large int
	for i := 5; i < len(a); i++ {
		d := absAvatar(int(a[i]) - int(b[i]))
		absolute += d
		squares += d * d
		if d > 16 {
			large++
		}
	}
	n := len(a) - 5
	return absolute <= 3*n && squares <= 36*n && large*100 <= n
}

func absAvatar(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
