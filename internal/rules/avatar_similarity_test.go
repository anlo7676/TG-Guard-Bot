package rules

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func avatarFixture() *image.NRGBA {
	im := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			c := color.NRGBA{R: 240, G: 230, B: 210, A: 255}
			if x > 16 && x < 112 && y > 12 && y < 116 {
				c = color.NRGBA{R: 20, G: 25, B: 30, A: 255}
			}
			if x > 28 && x < 100 && y > 35 && y < 55 {
				c = color.NRGBA{R: 240, G: 190, B: 50, A: 255}
			}
			if x > 40 && x < 90 && y > 75 && y < 100 {
				c = color.NRGBA{R: 200, G: 210, B: 220, A: 255}
			}
			im.SetNRGBA(x, y, c)
		}
	}
	return im
}

func fingerprintTestImage(t *testing.T, im image.Image, quality int) (string, []byte) {
	t.Helper()
	var b bytes.Buffer
	var err error
	if quality > 0 {
		err = jpeg.Encode(&b, im, &jpeg.Options{Quality: quality})
	} else {
		err = png.Encode(&b, im)
	}
	if err != nil {
		t.Fatal(err)
	}
	hash, sig, err := AvatarFingerprint(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return hash, sig
}

func TestAvatarSameArtworkRecompressionAndResize(t *testing.T) {
	im := avatarFixture()
	hash, original := fingerprintTestImage(t, im, 0)
	for _, quality := range []int{75, 90} {
		other, sig := fingerprintTestImage(t, im, quality)
		if hash == other {
			t.Fatal("fixture must change exact pixels")
		}
		if !SimilarAvatar(original, sig) {
			t.Fatalf("recompression quality %d rejected", quality)
		}
	}
	resized := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			resized.Set(x, y, im.At(x/2, y/2))
		}
	}
	_, sig := fingerprintTestImage(t, resized, 90)
	if !SimilarAvatar(original, sig) {
		t.Fatal("same image resized rejected")
	}
}

func TestAvatarSimilarityRejectsUnrelatedLowDetailAndMalformed(t *testing.T) {
	im := avatarFixture()
	_, original := fingerprintTestImage(t, im, 0)
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			c := im.NRGBAAt(x, y)
			c.R = 255 - c.R
			c.G = 255 - c.G
			c.B = 255 - c.B
			im.SetNRGBA(x, y, c)
		}
	}
	_, different := fingerprintTestImage(t, im, 0)
	if SimilarAvatar(original, different) {
		t.Fatal("different artwork matched")
	}
	flat := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	_, flatSig := fingerprintTestImage(t, flat, 0)
	if SimilarAvatar(flatSig, flatSig) {
		t.Fatal("blank image must not be fuzzy template")
	}
	changed := append([]byte(nil), original...)
	changed[1] = 0
	changed[2] = 64
	if SimilarAvatar(original, changed) {
		t.Fatal("aspect-ratio change matched")
	}
	changed = append([]byte(nil), original...)
	changed[0] = 2
	for _, bad := range [][]byte{nil, original[:20], changed} {
		if SimilarAvatar(original, bad) {
			t.Fatal("invalid signature matched")
		}
	}
	im = avatarFixture()
	for y := 32; y < 64; y++ {
		for x := 32; x < 96; x++ {
			im.Set(x, y, color.NRGBA{R: 200, G: 80, B: 100, A: 255})
		}
	}
	_, different = fingerprintTestImage(t, im, 0)
	if SimilarAvatar(original, different) {
		t.Fatal("edited artwork matched")
	}
}
