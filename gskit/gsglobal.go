package gskit

/*
#define _EE
#include <gsKit.h>
*/
import "C"
import "unsafe"

// GSGlobal is gsKit's global state (GSGLOBAL). Reads and writes go straight
// to the native struct, so nothing gsKit changes itself is lost.
type GSGlobal struct {
	native *C.struct_gsGlobal
}

func (g GSGlobal) toNative() *C.struct_gsGlobal { return g.native }

// Native is the GSGLOBAL pointer, for packages with C code of their own.
func (g GSGlobal) Native() unsafe.Pointer { return unsafe.Pointer(g.native) }

func (g GSGlobal) Width() int            { return int(g.native.Width) }
func (g GSGlobal) Height() int           { return int(g.native.Height) }
func (g GSGlobal) PSM() int              { return int(g.native.PSM) }
func (g GSGlobal) PSMZ() int             { return int(g.native.PSMZ) }
func (g GSGlobal) DoubleBuffering() bool { return g.native.DoubleBuffering != 0 }
func (g GSGlobal) ZBuffering() bool      { return g.native.ZBuffering != 0 }
func (g GSGlobal) PrimAlphaEnable() bool { return g.native.PrimAlphaEnable != 0 }
func (g GSGlobal) PrimAlpha() uint64     { return uint64(g.native.PrimAlpha) }
func (g GSGlobal) ZBuffer() uint32       { return uint32(g.native.ZBuffer) }

// The mode settings take effect at InitScreen.
func (g GSGlobal) SetWidth(w int)            { g.native.Width = C.int(w) }
func (g GSGlobal) SetHeight(h int)           { g.native.Height = C.int(h) }
func (g GSGlobal) SetPSM(psm int)            { g.native.PSM = C.int(psm) }
func (g GSGlobal) SetPSMZ(psmz int)          { g.native.PSMZ = C.int(psmz) }
func (g GSGlobal) SetDoubleBuffering(b bool) { g.native.DoubleBuffering = boolToCuchar(b) }
func (g GSGlobal) SetZBuffering(b bool)      { g.native.ZBuffering = boolToCuchar(b) }
func (g GSGlobal) SetPrimAlphaEnable(b bool) { g.native.PrimAlphaEnable = boolToCint(b) }
func (g GSGlobal) SetInterlace(v int)        { g.native.Interlace = C.short(v) }
func (g GSGlobal) SetField(v int)            { g.native.Field = C.short(v) }

// SetMode selects the video mode (GS_MODE_*) at the next InitScreen, which
// can be called again to switch modes while running. InitGlobal starts in
// the console's region (NTSC or PAL); SetWidth, SetHeight, SetInterlace and
// SetField go with the mode: DTV 480p is GS_NONINTERLACED with GS_FRAME.
func (g GSGlobal) SetMode(m int) { g.native.Mode = C.short(m) }

func (g GSGlobal) Mode() int      { return int(g.native.Mode) }
func (g GSGlobal) Interlace() int { return int(g.native.Interlace) }
func (g GSGlobal) Field() int     { return int(g.native.Field) }

// Display is the display window InitScreen worked out for the mode and the
// frame buffer size (the DISPLAY1/2 registers): StartX in the mode's clock
// units (a pixel is MagH+1 of them), StartY in lines, DW and DH the window
// in those units, MagH and MagV the magnification minus one. The window is
// centred in the mode's active area.
type Display struct {
	StartX, StartY int
	MagH, MagV     int
	DW, DH         int
}

// Display reads the window set by the last InitScreen (or SetDisplay).
func (g GSGlobal) Display() Display {
	n := g.native
	return Display{int(n.StartX + n.StartXOffset), int(n.StartY + n.StartYOffset),
		int(n.MagH), int(n.MagV), int(n.DW), int(n.DH)}
}

// SetDisplay replaces the display window after InitScreen and writes it to
// DISPLAY1 and DISPLAY2 at once. The offsets set by SetDisplayOffset are
// dropped.
func (g GSGlobal) SetDisplay(d Display) {
	n := g.native
	n.StartX, n.StartY = C.int(d.StartX), C.int(d.StartY)
	n.StartXOffset, n.StartYOffset = 0, 0
	n.MagH, n.MagV = C.int(d.MagH), C.int(d.MagV)
	n.DW, n.DH = C.int(d.DW), C.int(d.DH)
	C.gsKit_set_display_offset(n, 0, 0)
}

// SetDisplayOffset moves the picture by x (mode clock units) and y (lines)
// from where InitScreen put it, at once (centring correction).
func (g GSGlobal) SetDisplayOffset(x, y int) {
	C.gsKit_set_display_offset(g.native, C.int(x), C.int(y))
}

// SetOffset moves the window offset the primitives are placed with
// (2048*16, 2048*16 puts 0,0 at the buffer's top left): a view drawn
// lower in the buffer keeps its own 0,0.
func (g GSGlobal) SetOffset(x, y int) {
	g.native.OffsetX = C.int(x)
	g.native.OffsetY = C.int(y)
}

// Offset is the window offset in 1/16 pixels (see SetOffset).
func (g GSGlobal) Offset() (x, y int) { return int(g.native.OffsetX), int(g.native.OffsetY) }

// SetDithering turns dithering on for 16-bit frame buffers, with the
// matrix, at the next InitScreen.
func (g GSGlobal) SetDithering(on bool, matrix [16]int8) {
	g.native.Dithering = boolToCuchar(on)
	for i, v := range matrix {
		g.native.DitherMatrix[i] = C.schar(v)
	}
}
