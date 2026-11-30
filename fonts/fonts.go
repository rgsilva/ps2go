// Package fonts holds gsKit fonts (FNT format), embedded at compile time.
package fonts

import _ "embed"

//go:align 16
//go:embed arial.fnt
var Arial []byte

// Pixel is an 8x8 pixel font (tools/mkpixfont.py); draw it with the
// nearest filter at whole scales.
//
//go:align 16
//go:embed pixel.fnt
var Pixel []byte

// UI is Liberation Sans Bold 14 px (SIL OFL 1.1) with the same 16x16 cell
// layout, made by rops2/tools/mkuifont.py; draw it at scale 1 for crisp
// text.
//
//go:align 16
//go:embed ui.fnt
var UI []byte

// UI13 and UI12 are the same face at 13 and 12 px (mkuifont.py), the
// smaller UI sizes; draw them at scale 1.
//
//go:align 16
//go:embed ui13.fnt
var UI13 []byte

//go:align 16
//go:embed ui12.fnt
var UI12 []byte
