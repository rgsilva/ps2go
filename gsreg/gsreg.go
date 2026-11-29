// Package gsreg builds GS register values (no cgo, host-testable): the
// alpha blend equation, the dither matrix and switches. Bit layouts follow
// the GS User's Manual; gsmesh writes them into its packets.
package gsreg

// Register addresses.
const (
	ALPHA1   = 0x42
	DIMX     = 0x44
	DTHE     = 0x45
	COLCLAMP = 0x46
	TEST1    = 0x47
	PABE     = 0x49
	FBA1     = 0x4A
)

// Blend inputs of the ALPHA register: A, B and D take a colour, C an alpha.
const (
	Cs   = 0 // source colour
	Cd   = 1 // frame buffer colour
	Zero = 2 // 0
	As   = 0 // source alpha (0x80 = 1.0)
	Ad   = 1 // frame buffer alpha (1 bit in CT16)
	Fix  = 2 // the FIX field
)

// Alpha is the ALPHA register: Cv = ((A - B) * C >> 7) + D.
func Alpha(a, b, c, d uint8, fix uint8) uint64 {
	return uint64(a&3) | uint64(b&3)<<2 | uint64(c&3)<<4 | uint64(d&3)<<6 | uint64(fix)<<32
}

// The equations of the effect layers.
var (
	// Blend: (Cs - Cd) * As + Cd.
	Blend = Alpha(Cs, Cd, As, Cd, 0)
	// Add: Cs * As + Cd.
	Add = Alpha(Cs, Zero, As, Cd, 0)
)

// Dither builds the DIMX register from a 4x4 matrix (row-major) of values
// -4..3: each a 3-bit two's complement field, 4 bits apart.
func Dither(m [16]int8) uint64 {
	var v uint64
	for i, d := range m {
		v |= uint64(uint8(d)&7) << (4 * uint(i))
	}
	return v
}

// DitherAt returns the value DIMX adds at screen pixel (x, y).
func DitherAt(dimx uint64, x, y int) int {
	f := int(dimx >> (4 * uint((y&3)*4+x&3)) & 7)
	if f >= 4 {
		f -= 8
	}
	return f
}

// Bool is a one-bit register (DTHE, COLCLAMP, PABE, FBA).
func Bool(on bool) uint64 {
	if on {
		return 1
	}
	return 0
}
