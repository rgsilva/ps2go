package fonts

import (
	"encoding/binary"
	"errors"
)

// A T8 font file is a FNT font already in the form gskit draws (its atlas
// as 8-bit alpha indices), so a program can use it in place
// (gskit.InitFontT8) without the 32-bit atlas: the FNT header with magic
// "BFT8", the 256-byte width table, then texW x texH index bytes. T8Header
// is the offset of the indices (a multiple of 16).
const T8Header = 32 + 256

// T8 converts a FNT file (white ink in the blue channel over the colour of
// the first pixel) to a T8 font file: the ink as alpha on the GS scale,
// 1..0x80 where there is ink, 0 elsewhere.
func T8(fnt []byte) ([]byte, error) {
	if len(fnt) < T8Header+4 || string(fnt[:4]) != "BFNT" {
		return nil, errors.New("fonts: not a FNT file")
	}
	w, h := int(binary.LittleEndian.Uint32(fnt[4:])), int(binary.LittleEndian.Uint32(fnt[8:]))
	src := fnt[T8Header:]
	if w <= 0 || h <= 0 || w > 1024 || h > 1024 || len(src) < 4*w*h {
		return nil, errors.New("fonts: bad FNT atlas size")
	}
	out := make([]byte, T8Header+w*h)
	copy(out, fnt[:T8Header])
	copy(out, "BFT8")
	px := out[T8Header:]
	key := [4]byte{src[0], src[1], src[2], src[3]}
	for i := range px {
		s := src[4*i:]
		a := byte(0)
		if [4]byte{s[0], s[1], s[2], s[3]} != key {
			a = s[2]
			if a > 0x80 {
				a = 0x80
			}
			if a == 0 {
				a = 1
			}
		}
		px[i] = a
	}
	return out, nil
}
