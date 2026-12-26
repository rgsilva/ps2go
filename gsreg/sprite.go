package gsreg

// SpriteUV returns the UV pair (whole multiples of 1/16, as the 12.4
// register holds them) that maps n texels from t0 onto a sprite edge of px
// whole pixels. The GS samples each pixel at its top-left corner, so the
// pair is moved by half a pixel's texel step: pixel i reads texel
// t0 + (i + 0.5) * n / px, never a texel boundary at 1:1 or 2:1.
func SpriteUV(t0, n, px int) (u0, u1 float32) {
	if px <= 0 {
		return float32(t0), float32(t0 + n)
	}
	off := float32((n*16+px)/(2*px)) / 16
	return float32(t0) + off, float32(t0+n) + off
}
