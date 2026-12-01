// Package gsmesh draws static meshes (textured, Gouraud-shaded,
// perspective-correct, Z-buffered) with all vertex work on the EE: each
// position is projected once in float32, and every primitive is written as
// REGLIST GIF packets (RGBAQ, ST, XYZ2: 24 bytes a vertex) into a
// double-buffered DMA buffer that gsKit's draw queue sends by reference, in
// order with gsKit's own primitives.
//
// A frame: Begin, SetCamera, Draw each mesh, Flush, then gskit.QueueExec.
// Z is 1/w scaled so that w = near gives 65535: use a 16-bit Z buffer with
// the GEQUAL test (gskit.GS_ZTEST_ON).
package gsmesh

/*
#define _EE
#include <kernel.h>

static void ps2go_mesh_sync(void) { __asm__ __volatile__("sync"); }
static void ps2go_mesh_writeback(void) { FlushCache(0); }
*/
import "C"

import (
	"math"
	"unsafe"

	"github.com/rgsilva/ps2go/gskit"
	"github.com/rgsilva/ps2go/gsreg"
	"github.com/rgsilva/ps2go/vec"
)

// Batch kinds.
const (
	// Quads: 4 corners a quad in strip order (triangles 0-1-2 and 1-2-3).
	Quads = iota
	// Triangles: 3 corners a triangle.
	Triangles
	// Strips: Lens[i] corners a strip; a strip is drawn whole or not at all.
	Strips
)

// Corner is a vertex of a primitive: a position of the mesh, its color
// (RGBA, 0x80 is 1.0) and texture coordinates (0..1 across the texture,
// repeating outside).
type Corner struct {
	Pos   uint16
	_     uint16
	Color uint32
	U, V  float32
}

// Batch is a run of primitives with one texture. With Cull, primitives
// whose first three corners are clockwise on screen are not drawn (Quads
// and Triangles only). With Blend, they are alpha blended with the
// equation of the ALPHA register (gskit.SetPrimAlpha).
type Batch struct {
	Tex     *gskit.GSTexture
	Kind    int
	Cull    bool
	Blend   bool
	Corners []Corner
	Lens    []uint16
}

// Mesh is a static chunk of geometry: positions shared by the corners of
// its batches. Call Update after building or changing it.
type Mesh struct {
	Pos     []vec.Vec3
	Batches []Batch

	min, max   vec.Vec3
	words      int // packet size bound in 64-bit words (REGLIST)
	triCorners int
}

// Stats counts what the frame's Draw calls did.
type Stats struct {
	Meshes   int // meshes drawn
	Culled   int // meshes outside the view
	Clipped  int // meshes drawn with per-primitive tests (near plane or guard band crossed)
	Overflow int // meshes not drawn: the buffer was full
	Vertices int // positions projected
	Prims    int // triangles sent
	Rejected int // triangles dropped: near plane, guard band, off screen or back face
	Bytes    int // packet bytes written
}

// Outcode bits.
const (
	cLeft = 1 << iota
	cRight
	cTop
	cBottom
	cGuard
	cNear

	cScreen = cLeft | cRight | cTop | cBottom
	cReject = cGuard | cNear
)

const (
	regPRIM    = 0x00
	regRGBAQ   = 0x01
	regST      = 0x02
	regXYZ2    = 0x05
	regTEX0    = 0x06
	regCLAMP   = 0x08
	regTEX1    = 0x14
	regMIPTBP1 = 0x34
	regALPHA1  = 0x42
	regZBUF1   = 0x4E
	primTri    = 3
	primStrip  = 4
	primShaded = 1<<3 | 1<<4 // IIP, TME
	primBlend  = 1 << 6      // ABE
	flgReglist = 1
	eop        = 1 << 15 // every tag ends its GIF packet
	maxLoop    = 0x7FFF
	quadRegs   = 13 // PRIM + 4 * (RGBAQ ST XYZ2)
	quadLoops  = maxLoop
	triLoops   = maxLoop / 3 * 3
	adLoops    = maxLoop / 9 * 3 // vertices a tag in A+D
	vertRegs   = regRGBAQ | regST<<4 | regXYZ2<<8
)

var quadRegList = uint64(regPRIM) | uint64(vertRegs)<<4 | uint64(vertRegs)<<16 |
	uint64(vertRegs)<<28 | uint64(vertRegs)<<40

// Packet formats of Triangles batches (SetFormat). Quads and Strips are
// always REGLIST.
const (
	FormatReglist = iota // 24 bytes a vertex
	FormatPacked         // PACKED ST, RGBAQ, XYZ2: 48 bytes a vertex
	FormatAD             // A+D: 48 bytes a vertex
)

// pvert is a projected position.
type pvert struct {
	xyz  uint64  // XYZ2 word
	q    float32 // 1/w
	code uint32  // outcode (clipped meshes only)
	x, y float32 // screen position in 1/16 pixels, GS offset added
}

// Renderer builds the GIF packets of a frame.
type Renderer struct {
	gs     gskit.GSGlobal
	mem    [2][]uint64
	phys   [2]uint32
	cur    int
	base   uintptr // where the current buffer is written (cached or UCAB)
	words  int     // buffer size in 64-bit words
	n      int     // words written this frame
	sent   int     // words handed to the queue
	cached bool
	format int
	tex0   uint64 // TEX0 last written, 0 for none
	proj   []pvert

	rx, ry, rw   [4]float32
	near, zscale float32
	gx0, gx1     float32 // guard band, 1/16 pixels
	gy0, gy1     float32
	sx0, sx1     float32 // screen
	sy0, sy1     float32
	Stats        Stats
	// Over all frames since ResetPeak: the most packet bytes one frame
	// used, and the frames that dropped meshes for want of room.
	PeakBytes, OverflowFrames int
}

// New allocates a renderer whose frames hold up to bytes of packets each
// (two buffers of that size).
func New(gs gskit.GSGlobal, bytes int) *Renderer {
	r := &Renderer{gs: gs, words: (bytes + 15) / 16 * 2}
	for i := range r.mem {
		buf := make([]uint64, r.words+2)
		a := uintptr(unsafe.Pointer(&buf[0]))
		off := int((16 - a%16) % 16 / 8)
		r.mem[i] = buf[off : off+r.words]
		r.phys[i] = uint32(uintptr(unsafe.Pointer(&r.mem[i][0]))) & 0x0FFFFFFF
	}
	C.ps2go_mesh_writeback()
	r.cur = 1
	r.Begin()
	return r
}

// SetCached chooses how packets are written: through the data cache, then
// written back at Flush (true), or through the uncached accelerated
// segment (false, the default). Takes effect at the next Begin.
func (r *Renderer) SetCached(on bool) {
	r.cached = on
	C.ps2go_mesh_writeback()
}

// SetFormat sets the packet format of Triangles batches (Format*), to
// compare their cost; REGLIST is the default and the smallest. PACKED and
// A+D packets sent frame after frame hang PCSX2 (cause not found); single
// frames draw correctly.
func (r *Renderer) SetFormat(f int) { r.format = f }

// Begin starts a frame in the other buffer; the GS may still be reading
// the previous one.
func (r *Renderer) Begin() {
	r.PeakBytes = max(r.PeakBytes, r.n*8)
	if r.Stats.Overflow > 0 {
		r.OverflowFrames++
	}
	r.cur ^= 1
	r.base = uintptr(r.phys[r.cur])
	if !r.cached {
		r.base |= 0x30000000
	}
	r.n, r.sent, r.tex0 = 0, 0, 0
	r.Stats = Stats{}
}

// ResetPeak starts a new PeakBytes and OverflowFrames window.
func (r *Renderer) ResetPeak() { r.PeakBytes, r.OverflowFrames = 0, 0 }

// Capacity is the packet bytes one frame holds.
func (r *Renderer) Capacity() int { return r.words * 8 }

// Reserve makes room for meshes of up to n positions, so that Draw does
// not allocate.
func (r *Renderer) Reserve(n int) {
	if cap(r.proj) < n {
		r.proj = make([]pvert, n)
	}
}

// SetCamera sets the world-to-clip matrix (clip w is the view depth, as
// vec.Perspective gives) and the nearest depth drawn.
func (r *Renderer) SetCamera(mvp *vec.Mat4, near float32) {
	w, h := float32(r.gs.Width()), float32(r.gs.Height())
	ox, oy := r.gs.Offset()
	fx, fy := float32(ox), float32(oy)
	for i := 0; i < 4; i++ {
		r.rx[i] = mvp[i]*w*8 + mvp[12+i]*(w*8+fx)
		r.ry[i] = -mvp[4+i]*h*8 + mvp[12+i]*(h*8+fy)
		r.rw[i] = mvp[12+i]
	}
	r.near = near
	r.zscale = near * 65535
	r.gx0, r.gx1 = 16, 65535-16
	r.gy0, r.gy1 = 16, 65535-16
	r.sx0, r.sx1 = fx, fx+w*16
	r.sy0, r.sy1 = fy, fy+h*16
}

// Flush hands the packets written since the last Flush to gsKit's draw
// queue. Call it before drawing with gsKit and before QueueExec.
func (r *Renderer) Flush() {
	if r.n == r.sent {
		return
	}
	if r.cached {
		C.ps2go_mesh_writeback()
	} else {
		C.ps2go_mesh_sync()
	}
	addr := r.phys[r.cur] + uint32(r.sent*8)
	for qw := (r.n - r.sent) / 2; qw > 0; {
		k := qw
		if k > gskit.QueueRefMax {
			k = gskit.QueueRefMax
		}
		gskit.QueueRef(r.gs, addr, k)
		addr += uint32(k * 16)
		qw -= k
	}
	r.sent = r.n
	r.tex0 = 0
}

// Update computes the mesh's bounds and packet size bound.
func (m *Mesh) Update() {
	if len(m.Pos) > 0 {
		m.min, m.max = m.Pos[0], m.Pos[0]
	}
	for _, p := range m.Pos {
		m.min.X, m.max.X = minf(m.min.X, p.X), maxf(m.max.X, p.X)
		m.min.Y, m.max.Y = minf(m.min.Y, p.Y), maxf(m.max.Y, p.Y)
		m.min.Z, m.max.Z = minf(m.min.Z, p.Z), maxf(m.max.Z, p.Z)
	}
	w := 0
	m.triCorners = 0
	for i := range m.Batches {
		b := &m.Batches[i]
		w += 2 + 10 // state
		switch b.Kind {
		case Quads:
			n := len(b.Corners) / 4
			w += (n/quadLoops+1)*3 + n*quadRegs
		case Triangles:
			n := len(b.Corners) / 3 * 3
			w += (n/adLoops+1)*3 + n*3
			m.triCorners += n
		case Strips:
			for _, l := range b.Lens {
				w += 4 + 2 + int(l)*3 + 1
			}
		}
	}
	m.words = w
}

func minf(a, b float32) float32 {
	if b < a {
		return b
	}
	return a
}

func maxf(a, b float32) float32 {
	if b > a {
		return b
	}
	return a
}

func (r *Renderer) codeXY(sx, sy float32) uint32 {
	var c uint32
	if sx < r.sx0 {
		c |= cLeft
	} else if sx > r.sx1 {
		c |= cRight
	}
	if sy < r.sy0 {
		c |= cTop
	} else if sy > r.sy1 {
		c |= cBottom
	}
	if sx < r.gx0 || sx > r.gx1 || sy < r.gy0 || sy > r.gy1 {
		c |= cGuard
	}
	return c
}

// Visible reports whether any of the mesh's bounding box may be on screen.
func (r *Renderer) Visible(m *Mesh) bool {
	and, _ := r.boxCodes(m)
	return and&(cScreen|cNear) == 0
}

// planeCode classifies a world position against the planes of the view
// (screen edges, guard band, near) without dividing, so that positions
// behind the eye are classified too.
func (r *Renderer) planeCode(x, y, z float32) uint32 {
	w := r.rw[0]*x + r.rw[1]*y + r.rw[2]*z + r.rw[3]
	sx := r.rx[0]*x + r.rx[1]*y + r.rx[2]*z + r.rx[3]
	sy := r.ry[0]*x + r.ry[1]*y + r.ry[2]*z + r.ry[3]
	var c uint32
	if w < r.near {
		c = cNear
	}
	if sx < r.sx0*w {
		c |= cLeft
	} else if sx > r.sx1*w {
		c |= cRight
	}
	if sy < r.sy0*w {
		c |= cTop
	} else if sy > r.sy1*w {
		c |= cBottom
	}
	if sx < r.gx0*w || sx > r.gx1*w || sy < r.gy0*w || sy > r.gy1*w {
		c |= cGuard
	}
	return c
}

func (r *Renderer) boxCodes(m *Mesh) (and, or uint32) {
	and = ^uint32(0)
	for i := 0; i < 8; i++ {
		x, y, z := m.min.X, m.min.Y, m.min.Z
		if i&1 != 0 {
			x = m.max.X
		}
		if i&2 != 0 {
			y = m.max.Y
		}
		if i&4 != 0 {
			z = m.max.Z
		}
		c := r.planeCode(x, y, z)
		and &= c
		or |= c
	}
	return
}

// Draw writes the mesh's packets, unless its bounding box is outside the
// view or the buffer is full; it reports whether it wrote anything.
// Triangles with a corner nearer than the near depth are dropped.
func (r *Renderer) Draw(m *Mesh) bool {
	if len(m.Pos) == 0 {
		return false
	}
	and, or := r.boxCodes(m)
	if and&(cScreen|cNear) != 0 {
		r.Stats.Culled++
		return false
	}
	words := m.words
	if r.format != FormatReglist {
		words += m.triCorners * 3
	}
	if r.n+words > r.words {
		r.Stats.Overflow++
		return false
	}
	if cap(r.proj) < len(m.Pos) {
		r.proj = make([]pvert, len(m.Pos))
	}
	clip := or&cReject != 0
	if clip {
		r.Stats.Clipped++
		r.projectCodes(m.Pos)
	} else {
		r.project(m.Pos)
	}
	r.Stats.Meshes++
	r.Stats.Vertices += len(m.Pos)
	p := r.base + uintptr(r.n*8)
	for i := range m.Batches {
		b := &m.Batches[i]
		if len(b.Corners) == 0 {
			continue
		}
		p = r.state(p, b)
		switch b.Kind {
		case Quads:
			p = r.quads(p, b, clip)
		case Triangles:
			if r.format == FormatReglist {
				p = r.triangles(p, b, clip)
			} else {
				p = r.trianglesWide(p, b, clip)
			}
		case Strips:
			p = r.strips(p, b, clip)
		}
	}
	r.Stats.Bytes += int(p-r.base) - r.n*8
	r.n = int(p-r.base) / 8
	return true
}

func put(p uintptr, v uint64) { *(*uint64)(unsafe.Pointer(p)) = v }

func adTag(n int) uint64 { return uint64(n) | eop | 1<<60 }

func reglistTag(loops, regs int) uint64 {
	return uint64(loops) | eop | flgReglist<<58 | uint64(regs)<<60
}

// texKey is what the texture registers depend on: TEX0, and the mip
// levels' addresses and K when it has levels.
func texKey(tex *gskit.GSTexture) uint64 {
	k := tex.TEX0()
	if tex.Mips() > 0 {
		k ^= tex.MIPTBP1()*0x9E3779B97F4A7C15 ^ tex.TEX1()
	}
	return k
}

// texRegN is the number of A+D registers texRegs writes for tex.
func texRegN(tex *gskit.GSTexture) int {
	if tex.Mips() > 0 {
		return 4
	}
	return 3
}

// state writes the batch's texture registers (when they change) and the
// PRIM of a triangle list.
func (r *Renderer) state(p uintptr, b *Batch) uintptr {
	tex0 := texKey(b.Tex)
	n := 0
	if tex0 != r.tex0 {
		n = texRegN(b.Tex)
	}
	if b.Kind == Triangles {
		n++
	}
	if n == 0 {
		return p
	}
	put(p, adTag(n))
	put(p+8, 0x0E)
	p += 16
	if tex0 != r.tex0 {
		p = r.texRegs(p, b.Tex, tex0)
	}
	if b.Kind == Triangles {
		put(p, primTri|primShaded|blendBit(b))
		put(p+8, regPRIM)
		p += 16
	}
	return p
}

// texRegs writes TEX0, TEX1, CLAMP (repeat) and, with mip levels,
// MIPTBP1 as A+D data; key is texKey(tex).
func (r *Renderer) texRegs(p uintptr, tex *gskit.GSTexture, key uint64) uintptr {
	put(p, tex.TEX0())
	put(p+8, regTEX0)
	put(p+16, tex.TEX1())
	put(p+24, regTEX1)
	put(p+32, 0)
	put(p+40, regCLAMP)
	r.tex0 = key
	if tex.Mips() > 0 {
		put(p+48, tex.MIPTBP1())
		put(p+56, regMIPTBP1)
		return p + 64
	}
	return p + 48
}

// ScreenVertex is a vertex already on the screen: X, Y in pixels from the
// top left, Z the 16-bit depth (larger is nearer), Q the perspective
// divisor (1/w; any constant for an affine mapping), U, V the texture
// coordinates (0..1 across the texture) and Color (RGBA, 0x80 is 1.0).
type ScreenVertex struct {
	X, Y, Z, Q float32
	U, V       float32
	Color      uint32
}

// Quad writes a textured quad of four screen vertices in strip order
// (triangles 0-1-2 and 1-2-3) into the frame's packets, in order with the
// meshes, alpha blended when blend. It reports false when the buffer is
// full.
func (r *Renderer) Quad(tex *gskit.GSTexture, v *[4]ScreenVertex, blend bool) bool {
	const words = 2 + 8 + 2 + quadRegs + 1
	if r.n+words > r.words {
		r.Stats.Overflow++
		return false
	}
	p := r.base + uintptr(r.n*8)
	start := p
	if key := texKey(tex); key != r.tex0 {
		put(p, adTag(texRegN(tex)))
		put(p+8, 0x0E)
		p = r.texRegs(p+16, tex, key)
	}
	put(p, reglistTag(1, quadRegs))
	put(p+8, quadRegList)
	p += 16
	prim := uint64(primStrip | primShaded)
	if blend {
		prim |= primBlend
	}
	put(p, prim)
	p += 8
	for i := range v {
		c := &v[i]
		q := c.Q
		put(p, uint64(c.Color)|uint64(math.Float32bits(q))<<32)
		put(p+8, uint64(math.Float32bits(c.U*q))|uint64(math.Float32bits(c.V*q))<<32)
		put(p+16, xyz2(screenXY(c.X*16+r.sx0), screenXY(c.Y*16+r.sy0), clampZ(c.Z)))
		p += 24
	}
	put(p, 0)
	p += 8
	r.Stats.Prims += 2
	r.Stats.Bytes += int(p - start)
	r.n = int(p-r.base) / 8
	return true
}

// SetAlpha writes the ALPHA register (gskit.GS_SETREG_ALPHA) into the
// frame's packets: the blend equation of the primitives drawn after it,
// in order with the meshes and quads. gsKit's own primitives keep using
// the register as left: set gskit's value back when done.
func (r *Renderer) SetAlpha(alpha uint64) bool { return r.ad(regALPHA1, alpha) }

// SetZWrite turns Z buffer writes on or off for the primitives after it
// (the test stays as set): translucent layers are drawn tested but not
// written. Turn it back on when done.
func (r *Renderer) SetZWrite(on bool) bool {
	z := uint64(r.gs.ZBuffer()/8192) | uint64(r.gs.PSMZ()&0xF)<<24
	if !on {
		z |= 1 << 32
	}
	return r.ad(regZBUF1, z)
}

// SetDither writes DIMX (gsreg.Dither) and DTHE for the primitives after
// it. gsKit's own DIMX packing sign-extends negative matrix values (every
// element then reads -1): write the matrix here at the start of a frame.
func (r *Renderer) SetDither(dimx uint64, on bool) bool {
	return r.ad(gsreg.DIMX, dimx) && r.ad(gsreg.DTHE, gsreg.Bool(on))
}

// ad writes one register as A+D data.
func (r *Renderer) ad(reg, v uint64) bool {
	if r.n+4 > r.words {
		r.Stats.Overflow++
		return false
	}
	p := r.base + uintptr(r.n*8)
	put(p, adTag(1))
	put(p+8, 0x0E)
	put(p+16, v)
	put(p+24, reg)
	r.n += 4
	r.Stats.Bytes += 32
	return true
}

func screenXY(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return v
}

func clampZ(z float32) float32 {
	if z < 0 {
		return 0
	}
	if z > 65535 {
		return 65535
	}
	return z
}

func blendBit(b *Batch) uint64 {
	if b.Blend {
		return primBlend
	}
	return 0
}

// vert writes one vertex: RGBAQ, ST, XYZ2.
func vert(p uintptr, c *Corner, v *pvert) {
	q := v.q
	put(p, uint64(c.Color)|uint64(math.Float32bits(q))<<32)
	put(p+8, uint64(math.Float32bits(c.U*q))|uint64(math.Float32bits(c.V*q))<<32)
	put(p+16, v.xyz)
}

// front reports whether a, b, c are counter-clockwise on screen.
func front(a, b, c *pvert) bool {
	return (b.x-a.x)*(c.y-a.y)-(b.y-a.y)*(c.x-a.x) < 0
}

// closeTag fills in a REGLIST tag at t for loops loops of regs registers
// and pads the data to a quadword; with no loops it removes the tag.
func closeTag(t, p uintptr, loops, regs int) uintptr {
	if loops == 0 {
		return t
	}
	put(t, reglistTag(loops, regs))
	if loops*regs%2 != 0 {
		put(p, 0)
		p += 8
	}
	return p
}

func (r *Renderer) quads(p uintptr, b *Batch, clip bool) uintptr {
	proj := unsafe.Pointer(&r.proj[0])
	cs := unsafe.Pointer(&b.Corners[0])
	n := len(b.Corners) / 4
	prim := uint64(primStrip|primShaded) | blendBit(b)
	t := p
	put(t+8, quadRegList)
	p += 16
	loops, rejected := 0, 0
	for i := 0; i < n; i++ {
		c := (*[4]Corner)(unsafe.Add(cs, i*64))
		v0 := (*pvert)(unsafe.Add(proj, int(c[0].Pos)*24))
		v1 := (*pvert)(unsafe.Add(proj, int(c[1].Pos)*24))
		v2 := (*pvert)(unsafe.Add(proj, int(c[2].Pos)*24))
		v3 := (*pvert)(unsafe.Add(proj, int(c[3].Pos)*24))
		if clip {
			if (v0.code|v1.code|v2.code|v3.code)&cReject != 0 ||
				v0.code&v1.code&v2.code&v3.code&cScreen != 0 {
				rejected += 2
				continue
			}
		}
		if b.Cull && !front(v0, v1, v2) {
			rejected += 2
			continue
		}
		put(p, prim)
		vert(p+8, &c[0], v0)
		vert(p+32, &c[1], v1)
		vert(p+56, &c[2], v2)
		vert(p+80, &c[3], v3)
		p += quadRegs * 8
		loops++
		if loops == quadLoops {
			p = closeTag(t, p, loops, quadRegs)
			t = p
			put(t+8, quadRegList)
			p += 16
			loops = 0
		}
	}
	r.Stats.Prims += (n - rejected/2) * 2
	r.Stats.Rejected += rejected
	if loops == 0 {
		return t
	}
	return closeTag(t, p, loops, quadRegs)
}

func (r *Renderer) triangles(p uintptr, b *Batch, clip bool) uintptr {
	proj := unsafe.Pointer(&r.proj[0])
	cs := unsafe.Pointer(&b.Corners[0])
	n := len(b.Corners) / 3
	t := p
	put(t+8, vertRegs)
	p += 16
	loops, rejected := 0, 0
	for i := 0; i < n; i++ {
		c := (*[3]Corner)(unsafe.Add(cs, i*48))
		v0 := (*pvert)(unsafe.Add(proj, int(c[0].Pos)*24))
		v1 := (*pvert)(unsafe.Add(proj, int(c[1].Pos)*24))
		v2 := (*pvert)(unsafe.Add(proj, int(c[2].Pos)*24))
		if clip {
			if (v0.code|v1.code|v2.code)&cReject != 0 || v0.code&v1.code&v2.code&cScreen != 0 {
				rejected++
				continue
			}
		}
		if b.Cull && !front(v0, v1, v2) {
			rejected++
			continue
		}
		vert(p, &c[0], v0)
		vert(p+24, &c[1], v1)
		vert(p+48, &c[2], v2)
		p += 72
		loops += 3
		if loops == triLoops {
			p = closeTag(t, p, loops, 3)
			t = p
			put(t+8, vertRegs)
			p += 16
			loops = 0
		}
	}
	r.Stats.Prims += n - rejected
	r.Stats.Rejected += rejected
	if loops == 0 {
		return t
	}
	return closeTag(t, p, loops, 3)
}

// trianglesWide is triangles in the PACKED or A+D format.
func (r *Renderer) trianglesWide(p uintptr, b *Batch, clip bool) uintptr {
	proj := unsafe.Pointer(&r.proj[0])
	cs := unsafe.Pointer(&b.Corners[0])
	n := len(b.Corners) / 3
	limit, tag, regs, loops := triLoops, eop|uint64(3)<<60, uint64(regST|regRGBAQ<<4|regXYZ2<<8), uint64(1)
	if r.format == FormatAD {
		limit, tag, regs, loops = adLoops, eop|uint64(1)<<60, 0x0E, 3
	}
	t := p
	p += 16
	verts, rejected := 0, 0
	for i := 0; i < n; i++ {
		c := (*[3]Corner)(unsafe.Add(cs, i*48))
		v0 := (*pvert)(unsafe.Add(proj, int(c[0].Pos)*24))
		v1 := (*pvert)(unsafe.Add(proj, int(c[1].Pos)*24))
		v2 := (*pvert)(unsafe.Add(proj, int(c[2].Pos)*24))
		if clip {
			if (v0.code|v1.code|v2.code)&cReject != 0 || v0.code&v1.code&v2.code&cScreen != 0 {
				rejected++
				continue
			}
		}
		if b.Cull && !front(v0, v1, v2) {
			rejected++
			continue
		}
		if r.format == FormatAD {
			vertAD(p, &c[0], v0)
			vertAD(p+48, &c[1], v1)
			vertAD(p+96, &c[2], v2)
		} else {
			vertPacked(p, &c[0], v0)
			vertPacked(p+48, &c[1], v1)
			vertPacked(p+96, &c[2], v2)
		}
		p += 144
		verts += 3
		if verts == limit {
			put(t, tag|uint64(verts)*loops)
			put(t+8, regs)
			t = p
			p += 16
			verts = 0
		}
	}
	r.Stats.Prims += n - rejected
	r.Stats.Rejected += rejected
	if verts == 0 {
		return t
	}
	put(t, tag|uint64(verts)*loops)
	put(t+8, regs)
	return p
}

func vertPacked(p uintptr, c *Corner, v *pvert) {
	q := v.q
	col := uint64(c.Color)
	put(p, uint64(math.Float32bits(c.U*q))|uint64(math.Float32bits(c.V*q))<<32)
	put(p+8, uint64(math.Float32bits(q)))
	put(p+16, col&0xFF|(col>>8&0xFF)<<32)
	put(p+24, col>>16&0xFF|(col>>24)<<32)
	put(p+32, v.xyz&0xFFFF|(v.xyz>>16&0xFFFF)<<32)
	put(p+40, v.xyz>>32)
}

func vertAD(p uintptr, c *Corner, v *pvert) {
	q := v.q
	put(p, uint64(c.Color)|uint64(math.Float32bits(q))<<32)
	put(p+8, regRGBAQ)
	put(p+16, uint64(math.Float32bits(c.U*q))|uint64(math.Float32bits(c.V*q))<<32)
	put(p+24, regST)
	put(p+32, v.xyz)
	put(p+40, regXYZ2)
}

func (r *Renderer) strips(p uintptr, b *Batch, clip bool) uintptr {
	proj := unsafe.Pointer(&r.proj[0])
	cs := unsafe.Pointer(&b.Corners[0])
	k := 0
	for _, l16 := range b.Lens {
		l := int(l16)
		if k+l > len(b.Corners) {
			break
		}
		first := k
		k += l
		if l < 3 {
			continue
		}
		if clip {
			and, or := ^uint32(0), uint32(0)
			for j := first; j < first+l; j++ {
				c := (*Corner)(unsafe.Add(cs, j*16))
				code := (*pvert)(unsafe.Add(proj, int(c.Pos)*24)).code
				and &= code
				or |= code
			}
			if or&cReject != 0 || and&cScreen != 0 {
				r.Stats.Rejected += l - 2
				continue
			}
		}
		put(p, adTag(1))
		put(p+8, 0x0E)
		put(p+16, primStrip|primShaded|blendBit(b))
		put(p+24, regPRIM)
		put(p+32, reglistTag(l, 3))
		put(p+40, vertRegs)
		p += 48
		for j := first; j < first+l; j++ {
			c := (*Corner)(unsafe.Add(cs, j*16))
			vert(p, c, (*pvert)(unsafe.Add(proj, int(c.Pos)*24)))
			p += 24
		}
		if l%2 != 0 {
			put(p, 0)
			p += 8
		}
		r.Stats.Prims += l - 2
	}
	return p
}

// magic added to a float32 in 0..2^22 leaves its integer part (truncated)
// in the low mantissa bits.
const magic = 3 << 22

// xyz2 packs screen x, y (1/16 pixels) and z into an XYZ2 word.
func xyz2(sx, sy, z float32) uint64 {
	ix := math.Float32bits(sx+magic) & 0xFFFF
	iy := math.Float32bits(sy+magic) & 0xFFFF
	iz := math.Float32bits(z+magic) & 0xFFFF
	return uint64(ix|iy<<16) | uint64(iz)<<32
}

// project transforms positions known to be inside the guard band and in
// front of the near plane.
func (r *Renderer) project(pos []vec.Vec3) {
	x0, x1, x2, x3 := r.rx[0], r.rx[1], r.rx[2], r.rx[3]
	y0, y1, y2, y3 := r.ry[0], r.ry[1], r.ry[2], r.ry[3]
	w0, w1, w2, w3 := r.rw[0], r.rw[1], r.rw[2], r.rw[3]
	zs := r.zscale
	src := unsafe.Pointer(&pos[0])
	dst := unsafe.Pointer(&r.proj[0])
	for i := 0; i < len(pos); i++ {
		p := (*vec.Vec3)(unsafe.Add(src, i*12))
		v := (*pvert)(unsafe.Add(dst, i*24))
		x, y, z := p.X, p.Y, p.Z
		q := 1 / (w0*x + w1*y + w2*z + w3)
		sx := (x0*x + x1*y + x2*z + x3) * q
		sy := (y0*x + y1*y + y2*z + y3) * q
		v.q, v.x, v.y = q, sx, sy
		v.xyz = xyz2(sx, sy, q*zs)
	}
}

// projectCodes is project with outcodes, for meshes that cross the near
// plane or the guard band.
func (r *Renderer) projectCodes(pos []vec.Vec3) {
	x0, x1, x2, x3 := r.rx[0], r.rx[1], r.rx[2], r.rx[3]
	y0, y1, y2, y3 := r.ry[0], r.ry[1], r.ry[2], r.ry[3]
	w0, w1, w2, w3 := r.rw[0], r.rw[1], r.rw[2], r.rw[3]
	zs, near := r.zscale, r.near
	src := unsafe.Pointer(&pos[0])
	dst := unsafe.Pointer(&r.proj[0])
	for i := 0; i < len(pos); i++ {
		p := (*vec.Vec3)(unsafe.Add(src, i*12))
		v := (*pvert)(unsafe.Add(dst, i*24))
		x, y, z := p.X, p.Y, p.Z
		w := w0*x + w1*y + w2*z + w3
		if w < near {
			v.code = cNear
			continue
		}
		q := 1 / w
		sx := (x0*x + x1*y + x2*z + x3) * q
		sy := (y0*x + y1*y + y2*z + y3) * q
		v.code = r.codeXY(sx, sy)
		v.q, v.x, v.y = q, sx, sy
		v.xyz = xyz2(sx, sy, q*zs)
	}
}
