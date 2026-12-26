package gskit

import "github.com/rgsilva/ps2go/gsreg"

// PrimSpriteTexels draws the texel rectangle (u,v) w x h of tex as the
// sprite (x1,y1)-(x2,y2) in whole pixels, each pixel reading the texel
// under its centre (gsreg.SpriteUV). gsKit clamps UV to the texture size:
// a rectangle on the texture's right or bottom edge reads slightly short.
func PrimSpriteTexels(gs GSGlobal, tex *GSTexture, x1, y1, x2, y2, z, u, v, w, h int, color uint64) {
	u1, u2 := gsreg.SpriteUV(u, w, x2-x1)
	v1, v2 := gsreg.SpriteUV(v, h, y2-y1)
	PrimSpriteTexture3D(gs, tex, float32(x1), float32(y1), z, u1, v1, float32(x2), float32(y2), z, u2, v2, color)
}
