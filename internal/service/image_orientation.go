package service

import (
	"bytes"
	"encoding/binary"
	"image"
)

// jpegOrientation reads the first valid EXIF orientation without trusting offsets.
func jpegOrientation(body []byte) int {
	if len(body) < 2 || body[0] != 0xff || body[1] != 0xd8 {
		return 1
	}
	for pos := 2; pos+4 <= len(body); {
		if body[pos] != 0xff {
			return 1
		}
		for pos < len(body) && body[pos] == 0xff {
			pos++
		}
		if pos >= len(body) {
			return 1
		}
		marker := body[pos]
		pos++
		if marker == 0xda || marker == 0xd9 {
			return 1
		}
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if pos+2 > len(body) {
			return 1
		}
		size := int(binary.BigEndian.Uint16(body[pos : pos+2]))
		if size < 2 || size > len(body)-pos {
			return 1
		}
		segment := body[pos+2 : pos+size]
		if marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			if orientation := tiffOrientation(segment[6:]); orientation != 0 {
				return orientation
			}
		}
		pos += size
	}
	return 1
}

func tiffOrientation(data []byte) int {
	if len(data) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(data[2:4]) != 42 {
		return 0
	}
	offset := uint64(order.Uint32(data[4:8]))
	if offset+2 > uint64(len(data)) {
		return 0
	}
	count := uint64(order.Uint16(data[offset : offset+2]))
	for i := uint64(0); i < count; i++ {
		start := offset + 2 + i*12
		if start+12 > uint64(len(data)) {
			return 0
		}
		entry := data[start : start+12]
		if order.Uint16(entry[:2]) != 0x0112 {
			continue
		}
		if order.Uint16(entry[2:4]) != 3 || order.Uint32(entry[4:8]) != 1 {
			return 0
		}
		value := int(order.Uint16(entry[8:10]))
		if value >= 1 && value <= 8 {
			return value
		}
		return 0
	}
	return 0
}

func orientImage(source image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return source
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	targetWidth, targetHeight := width, height
	if orientation >= 5 {
		targetWidth, targetHeight = height, width
	}
	target := image.NewNRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			dx, dy := x, y
			switch orientation {
			case 2:
				dx = width - 1 - x
			case 3:
				dx, dy = width-1-x, height-1-y
			case 4:
				dy = height - 1 - y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = height-1-y, x
			case 7:
				dx, dy = height-1-y, width-1-x
			case 8:
				dx, dy = y, width-1-x
			}
			target.Set(dx, dy, source.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return target
}
