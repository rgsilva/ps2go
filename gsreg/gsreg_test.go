package gsreg

import "testing"

func TestAlpha(t *testing.T) {
	// GS manual: A bits 0-1, B 2-3, C 4-5, D 6-7, FIX 32-39.
	if Blend != 0x44 {
		t.Fatalf("blend = %#x, want 0x44 (A=Cs B=Cd C=As D=Cd)", Blend)
	}
	if Add != 0x48 {
		t.Fatalf("add = %#x, want 0x48 (A=Cs B=0 C=As D=Cd)", Add)
	}
	if v := Alpha(Cs, Zero, Fix, Cd, 0x80); v != 0x80_0000_0068 {
		t.Fatalf("fix = %#x", v)
	}
}

func TestDither(t *testing.T) {
	m := [16]int8{-4, 2, -3, 3, 0, -2, 1, -1, -3, 3, -4, 2, 1, -1, 0, -2}
	v := Dither(m)
	for i, d := range m {
		if got := DitherAt(v, i&3, i>>2); got != int(d) {
			t.Fatalf("element %d = %d, want %d (dimx %#x)", i, got, d, v)
		}
		if f := v >> (4 * uint(i)) & 0xF; f > 7 {
			t.Fatalf("element %d spills into bit 3: %#x", i, v)
		}
	}
	// The packing that sign-extends the elements (gsKit's GS_SETREG_DIMX
	// with signed values) sets every upper bit from the first negative
	// one: every element reads -1.
	var bad uint64
	for i, d := range m {
		if i == 14 {
			d = 0
		}
		bad |= uint64(int64(d)) << (4 * uint(i))
	}
	n := 0
	for i := 1; i < 16; i++ {
		if DitherAt(bad, i&3, i>>2) == -1 {
			n++
		}
	}
	if n != 15 {
		t.Fatalf("sign-extended packing: %d of 15 elements are -1", n)
	}
	if Bool(true) != 1 || Bool(false) != 0 {
		t.Fatal("bool")
	}
}
