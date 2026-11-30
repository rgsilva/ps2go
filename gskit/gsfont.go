package gskit

import (
	"encoding/binary"
	"fmt"
)

// GSFont is a gsKit FNT font drawn by this package rather than by gsKit:
// gsKit prints with additive blending (black text vanishes over a
// background) and advances by an unreliable width table. The atlas is
// converted to white glyphs with the ink as alpha, so any color blends
// correctly, and each glyph's advance is measured from its pixels. The
// atlas is 8-bit: the index is the alpha, the palette white with alpha
// 0..0x80 (a quarter of the VRAM of a 32-bit atlas, the same picture).
type GSFont struct {
	tex    *GSTexture
	pixels []byte // the converted atlas, kept alive for the texture
	clut   []byte
	texW   int
	cellW  int
	cellH  int
	widths [256]int16
	// first and last cell row with ink per glyph (-1: blank); a glyph is
	// drawn from the row above the first to the row below the last, so the
	// filter never reads the cell above (the overline on P).
	top, bot [256]int8
}

// The FNT file: a 32-byte header (magic, texture width and height, PSM,
// glyphs per row and column, cell width and height), a 256-byte width
// table, then a CT32 atlas of 16x16 cells where the ink is in the blue
// channel and the background is the color of the first pixel.
const (
	fntHeader = 32
	fntPixels = fntHeader + 256
	fntCells  = 16
)

// InitFontFromMemory prepares a FNT font from its file contents. Upload it
// with FontUpload before use.
func InitFontFromMemory(data []byte) *GSFont {
	f := &GSFont{
		texW:  int(binary.LittleEndian.Uint32(data[4:])),
		cellW: int(binary.LittleEndian.Uint32(data[24:])),
		cellH: int(binary.LittleEndian.Uint32(data[28:])),
	}
	texH := int(binary.LittleEndian.Uint32(data[8:]))
	src := data[fntPixels:]
	key := [4]byte{src[0], src[1], src[2], src[3]}
	// Ink as alpha on the GS scale (the palette index), in a 16-byte
	// aligned copy.
	buf := make([]byte, f.texW*texH+16)
	off := (16 - alignOf(buf)) % 16
	f.pixels = buf[off : off+f.texW*texH]
	for i := 0; i+4 <= len(src) && i/4 < len(f.pixels); i += 4 {
		a := byte(0)
		if [4]byte{src[i], src[i+1], src[i+2], src[i+3]} != key {
			a = src[i+2] // the blue channel is the ink, 0x7f at full strength
			if a > 0x80 {
				a = 0x80
			}
			if a == 0 {
				a = 1
			}
		}
		f.pixels[i/4] = a
	}
	f.initCLUT()
	f.measure(data[fntHeader:fntPixels])
	f.tex = NewTexture(f.texW, texH, GS_PSM_T8, GS_FILTER_LINEAR)
	f.tex.SetPalette(f.clut)
	return f
}

// InitFontT8 prepares a T8 font file (fonts.T8) and uses its atlas in
// place: data must stay alive and unchanged, and be 16-byte aligned
// (//go:align 16 on an embedded file). Upload it with FontUpload.
func InitFontT8(data []byte) *GSFont {
	f := &GSFont{
		texW:  int(binary.LittleEndian.Uint32(data[4:])),
		cellW: int(binary.LittleEndian.Uint32(data[24:])),
		cellH: int(binary.LittleEndian.Uint32(data[28:])),
	}
	texH := int(binary.LittleEndian.Uint32(data[8:]))
	f.pixels = data[fntPixels : fntPixels+f.texW*texH]
	f.initCLUT()
	f.measure(data[fntHeader:fntPixels])
	f.tex = NewTexture(f.texW, texH, GS_PSM_T8, GS_FILTER_LINEAR)
	f.tex.SetPalette(f.clut)
	return f
}

// initCLUT makes the palette: white, index = alpha (0..0x80), CSM1 order.
func (f *GSFont) initCLUT() {
	cbuf := make([]byte, 1024+16)
	coff := (16 - alignOf(cbuf)) % 16
	f.clut = cbuf[coff : coff+1024]
	for i := 0; i < 256; i++ {
		o := csm1(i) * 4
		a := byte(i)
		if i > 0x80 {
			a = 0x80
		}
		f.clut[o], f.clut[o+1], f.clut[o+2], f.clut[o+3] = 0xFF, 0xFF, 0xFF, a
	}
}

// csm1 is the position of palette index i in a CSM1 CLUT.
func csm1(i int) int {
	switch i & 0x18 {
	case 0x08:
		return i + 8
	case 0x10:
		return i - 8
	}
	return i
}

// measure sets each glyph's advance: the ink's leftmost run of columns
// plus a pixel of bearing (a stray pixel further right does not count),
// or the file's width for a blank glyph like the space.
func (f *GSFont) measure(table []byte) {
	for c := 0; c < 256; c++ {
		cx, cy := (c%fntCells)*f.cellW, (c/fntCells)*f.cellH
		last, started := -1, false
		f.top[c], f.bot[c] = -1, -1
		for y := 0; y < f.cellH; y++ {
			for x := 0; x < f.cellW; x++ {
				if i := (cy+y)*f.texW + cx + x; i < len(f.pixels) && f.pixels[i] != 0 {
					if f.top[c] < 0 {
						f.top[c] = int8(y)
					}
					f.bot[c] = int8(y)
					break
				}
			}
		}
		for x := 0; x < f.cellW; x++ {
			ink := false
			for y := 0; y < f.cellH && !ink; y++ {
				i := (cy+y)*f.texW + cx + x
				ink = i < len(f.pixels) && f.pixels[i] != 0
			}
			if ink {
				last, started = x, true
			} else if started {
				break
			}
		}
		if last < 0 {
			f.widths[c] = int16(table[c])
		} else {
			f.widths[c] = int16(last + 2)
		}
	}
}

// FontUpload sends the font's atlas to VRAM.
func FontUpload(g GSGlobal, font *GSFont) error {
	return font.tex.Upload(g, font.pixels)
}

// Reupload sends the atlas into newly allocated VRAM, after a
// VRAMRelease or a new InitScreen.
func (f *GSFont) Reupload(g GSGlobal) error {
	f.tex.SetData(f.pixels)
	return f.tex.Reupload(g)
}

// SetFilter sets the atlas sampling (GS_FILTER_*): nearest for pixel fonts.
func (f *GSFont) SetFilter(filter int) { f.tex.SetFilter(filter) }

func (f *GSFont) CharWidth() int  { return f.cellW }
func (f *GSFont) CharHeight() int { return f.cellH }

// TextWidth is the width of text printed at horizontal scale sx.
func (f *GSFont) TextWidth(text string, sx float32) float32 {
	w := float32(0)
	for i := 0; i < len(text); i++ {
		w += float32(f.widths[text[i]])*sx + 1
	}
	return w
}

// AddSpacing changes the advance of every glyph by delta pixels.
func (f *GSFont) AddSpacing(delta int) {
	for i := range f.widths {
		f.widths[i] += int16(delta)
	}
}

// Free releases the font's C memory (its VRAM stays allocated).
func (f *GSFont) Free() {
	f.tex.Free()
	f.pixels = nil
}

// FontPrint draws text at (x, y), scaled, in color (GS_SETREG_RGBAQ; the
// alpha modulates the glyphs). Newlines start a new line.
func FontPrint(g GSGlobal, font *GSFont, x, y float32, z int, scale float32, color uint64, text string) {
	FontPrintXY(g, font, x, y, z, scale, scale, color, text)
}

// FontPrintXY is FontPrint with separate horizontal and vertical scales.
func FontPrintXY(g GSGlobal, font *GSFont, x, y float32, z int, sx, sy float32, color uint64, text string) {
	cx, cy := x, y
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '\n' {
			cx, cy = x, cy+float32(font.cellH)*sy+1
			continue
		}
		w := float32(font.widths[c])
		if t := font.top[c]; t >= 0 {
			// rows t-1..bot+1 of the cell, kept inside it
			r0 := max(int(t)-1, 0)
			r1 := min(int(font.bot[c])+2, font.cellH)
			u := float32((int(c) % fntCells) * font.cellW)
			v := float32((int(c)/fntCells)*font.cellH + r0)
			PrimSpriteTexture3D(g, font.tex,
				cx, cy+float32(r0)*sy, z, u, v,
				cx+w*sx, cy+float32(r1)*sy, z, u+w, v+float32(r1-r0),
				color)
		}
		cx += w*sx + 1
	}
}

// alignOf is the address of b's first byte modulo 16.
func alignOf(b []byte) int {
	return int(uintptrOf(b) % 16)
}

func (f *GSFont) String() string {
	return fmt.Sprintf("font %dx%d cells", f.cellW, f.cellH)
}
