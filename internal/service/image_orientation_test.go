package service

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func exifJPEG(t *testing.T, orientation uint16, order binary.ByteOrder) []byte {
	t.Helper()
	source := image.NewRGBA(image.Rect(0, 0, 40, 20))
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, source, nil); err != nil {
		t.Fatal(err)
	}
	tiff := make([]byte, 26)
	if order == binary.LittleEndian {
		copy(tiff, "II")
	} else {
		copy(tiff, "MM")
	}
	order.PutUint16(tiff[2:], 42)
	order.PutUint32(tiff[4:], 8)
	order.PutUint16(tiff[8:], 1)
	order.PutUint16(tiff[10:], 0x0112)
	order.PutUint16(tiff[12:], 3)
	order.PutUint32(tiff[14:], 1)
	order.PutUint16(tiff[18:], orientation)
	segment := append([]byte("Exif\x00\x00"), tiff...)
	out := append([]byte{}, encoded.Bytes()[:2]...)
	out = append(out, 0xff, 0xe1, byte((len(segment)+2)>>8), byte(len(segment)+2))
	out = append(out, segment...)
	return append(out, encoded.Bytes()[2:]...)
}

func TestDisplayImageAppliesJPEGOrientation(t *testing.T) {
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for o := 1; o <= 8; o++ {
			body := exifJPEG(t, uint16(o), order)
			if got := jpegOrientation(body); got != o {
				t.Fatalf("orientation %d: got %d", o, got)
			}
			output, _, err := buildDisplayImage(body)
			if err != nil {
				t.Fatal(err)
			}
			result, err := jpeg.Decode(bytes.NewReader(output))
			if err != nil {
				t.Fatal(err)
			}
			w, h := 40, 20
			if o >= 5 {
				w, h = 20, 40
			}
			if result.Bounds().Dx() != w || result.Bounds().Dy() != h {
				t.Fatalf("orientation %d: unexpected bounds %v", o, result.Bounds())
			}
			if jpegOrientation(output) != 1 {
				t.Fatal("output must not retain orientation metadata")
			}
		}
	}
}

func TestOrientationPixelMapping(t *testing.T) {
	source := image.NewNRGBA(image.Rect(5, 7, 8, 9))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			source.SetNRGBA(x+5, y+7, color.NRGBA{R: uint8(y*3 + x + 1), A: 255})
		}
	}
	expected := [][]uint8{{1, 2, 3, 4, 5, 6}, {3, 2, 1, 6, 5, 4}, {6, 5, 4, 3, 2, 1}, {4, 5, 6, 1, 2, 3}, {1, 4, 2, 5, 3, 6}, {4, 1, 5, 2, 6, 3}, {6, 3, 5, 2, 4, 1}, {3, 6, 2, 5, 1, 4}}
	for o := 1; o <= 8; o++ {
		got := orientImage(source, o)
		bounds := got.Bounds()
		var pixels []uint8
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				r, _, _, _ := got.At(x, y).RGBA()
				pixels = append(pixels, uint8(r>>8))
			}
		}
		if !bytes.Equal(pixels, expected[o-1]) {
			t.Fatalf("orientation %d: %v", o, pixels)
		}
	}
}

func TestMalformedOrientationIsIgnored(t *testing.T) {
	body := exifJPEG(t, 6, binary.LittleEndian)
	for end := 0; end < len(body); end++ {
		_ = jpegOrientation(body[:end])
	}
	for _, data := range [][]byte{nil, []byte("bad exif"), {'I', 'I', 42, 0, 255, 255, 255, 255}} {
		if tiffOrientation(data) != 0 {
			t.Fatal("malformed metadata must be ignored")
		}
	}
}
