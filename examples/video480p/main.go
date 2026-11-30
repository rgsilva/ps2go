// video480p: a test card that switches video modes while running, to try
// 640x480 progressive output (DTV 480p) next to the 480i modes of the game.
// It starts in the safe default mode (like examples/smoke).
//
//	Cross     480i field mode, 640x448 (the game's mode)
//	Square    480i frame mode (640x224: the lines of one field)
//	Triangle  480p progressive, 640x480
//	L1        480p progressive with a 640x448 frame buffer (letterbox)
//	Circle    back to the previous mode
//	Start     keeps a new mode; without it the mode reverts after 10 s
//
// Serial markers: V480 enter ..., V480 mode=NAME w= h= interlace= field=
// vps= (vsyncs per second over 3 s), V480 revert ...
package main

import (
	"unsafe"

	"github.com/rgsilva/ps2go/debug"
	"github.com/rgsilva/ps2go/dmakit"
	"github.com/rgsilva/ps2go/fonts"
	"github.com/rgsilva/ps2go/gskit"
	"github.com/rgsilva/ps2go/gsreg"
	"github.com/rgsilva/ps2go/gsvideo"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/iop"
	"github.com/rgsilva/ps2go/libpad"
	"github.com/rgsilva/ps2go/sifrpc"
	"github.com/rgsilva/ps2go/ticks"
)

const (
	frameW       = 640
	safetySecs   = 10
	measureSecs  = 3 // window of the vsync marker
	settleFrames = 30
)

// The game's 16-bit dither matrix and its screen budget (CT16 x2 + Z16 at
// 640x448), for the comparison lines.
var ditherMatrix = [16]int8{-4, 2, -3, 3, 0, -2, 1, -1, -3, 3, -4, 2, 1, -1, 0, -2}

const gameScreenKB = 1680

type vmode struct {
	name      string
	mode      int // 0: the console's region (what InitGlobal chose)
	interlace int
	field     int
	height    int // 0: the default height of the region; -2: half of it
}

var modes = [4]vmode{
	{"480i-field", 0, gskit.GS_INTERLACED, gskit.GS_FIELD, 0},
	{"480i-frame", 0, gskit.GS_INTERLACED, gskit.GS_FRAME, -2},
	{"480p", gskit.GS_MODE_DTV_480P, gskit.GS_NONINTERLACED, gskit.GS_FRAME, 480},
	{"448p", gskit.GS_MODE_DTV_480P, gskit.GS_NONINTERLACED, gskit.GS_FRAME, 448},
}

var (
	gs         gskit.GSGlobal
	f12, f13   *gskit.GSFont
	f14        *gskit.GSFont
	texH       *gskit.GSTexture
	texV       *gskit.GSTexture
	texC       *gskit.GSTexture
	baseMode   int
	baseH      int
	frameH     int
	cur        int // the mode on screen
	prev       int // the mode before it
	safe       int // the last mode the user kept
	pending    bool
	until      uint64 // clock value at which a pending mode reverts
	clock      uint64 // EE cycles since the first frame
	lastTick   uint32
	frame      uint32
	vramScr    int // bytes of the frame buffers and Z in this mode
	vramFree   int
	display    gskit.Display
	vpsLive    int // vsyncs per second x100, last second
	fpsLive    int
	vpsMark    bool // the marker of this mode is out
	winClock   uint64
	winVsync   uint32
	winFrame   uint32
	modeClock  uint64 // clock at the mode's first measured frame
	modeVs     uint32
	modeFr     uint32
	modeSet    bool
	enterFrame uint32
	enterClock uint64
	dropped    int
	stat       [4]textBuf
	counter    textBuf
	banner     textBuf
)

// Pattern textures (64x64 CT32, 1:1 pixels), 16-byte aligned for the DMA.
//
//go:align 16
var patH [64 * 64 * 4]byte

//go:align 16
var patV [64 * 64 * 4]byte

//go:align 16
var patC [64 * 64 * 4]byte

type span struct{ x0, x1 int16 }

var (
	circ [96]span // 96 x 96
	ell  [96]span // 106 x 96: the circle with the 10:11 pixel aspect undone
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func rgb(r, g, b uint8) uint64 { return gskit.GS_SETREG_RGBAQ(r, g, b, 0x80, 0) }

var (
	white = rgb(0xFF, 0xFF, 0xFF)
	black = rgb(0, 0, 0)
	grey  = rgb(0x90, 0x90, 0x90)
	card  = rgb(0x10, 0x18, 0x30)
)

// textBuf formats text without allocating.
type textBuf struct {
	b [120]byte
	n int
}

func (t *textBuf) reset() *textBuf { t.n = 0; return t }

func (t *textBuf) s(str string) *textBuf {
	t.n += copy(t.b[t.n:], str)
	return t
}

func (t *textBuf) i(v int) *textBuf {
	if v < 0 {
		t.s("-")
		v = -v
	}
	var d [12]byte
	n := 0
	for {
		d[n] = byte('0' + v%10)
		n++
		v /= 10
		if v == 0 {
			break
		}
	}
	for n > 0 && t.n < len(t.b) {
		n--
		t.b[t.n] = d[n]
		t.n++
	}
	return t
}

// c writes v/100 with two decimals.
func (t *textBuf) c(v int) *textBuf {
	t.i(v / 100).s(".")
	if f := v % 100; f < 10 {
		t.s("0")
		t.i(f)
	} else {
		t.i(f)
	}
	return t
}

func (t *textBuf) str() string {
	if t.n == 0 {
		return ""
	}
	return unsafe.String(&t.b[0], t.n)
}

func isqrt(v int) int {
	r := 0
	for (r+1)*(r+1) <= v {
		r++
	}
	return r
}

// makeSpans fills the rows of a w x len(dst) ellipse.
func makeSpans(dst []span, w int) {
	h := len(dst)
	for y := range dst {
		cy := 2*y + 1 - h // twice the distance from the centre row
		hw := isqrt(w * w * (h*h - cy*cy) / (h * h))
		dst[y] = span{int16((w - hw + 1) / 2), int16((w + hw + 1) / 2)}
	}
}

func fillPattern(p []byte, f func(x, y int) bool) {
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			v := byte(0)
			if f(x, y) {
				v = 0xFF
			}
			o := (y*64 + x) * 4
			p[o], p[o+1], p[o+2], p[o+3] = v, v, v, 0x80
		}
	}
}

func main() {
	debug.Init()
	must(sifrpc.ResetAndPatchIOP())
	_, err := sifrpc.LoadModuleBuffer(iop.Freesio2)
	must(err)
	_, err = sifrpc.LoadModuleBuffer(iop.Freepad)
	must(err)
	must(libpad.Init())
	pad, err := libpad.PortOpen(libpad.PORT_0, libpad.SLOT_0)
	must(err)

	dmakit.Init(dmakit.D_CTRL_RELE_OFF, dmakit.D_CTRL_MFD_OFF, dmakit.D_CTRL_STS_UNSPEC,
		dmakit.D_CTRL_STD_OFF, dmakit.D_CTRL_RCYC_8, 1<<dmakit.DMA_CHANNEL_GIF)
	dmakit.ChannelInit(dmakit.DMA_CHANNEL_GIF)

	// The game's screen: CT16 x2 and Z16, 640 wide.
	gs = gskit.InitGlobal()
	gs.SetPSM(gskit.GS_PSM_CT16)
	gs.SetPSMZ(gskit.GS_PSMZ_16S)
	gs.SetDoubleBuffering(true)
	gs.SetZBuffering(true)
	must(gsvideo.CheckLayout(gs))
	baseMode, baseH = gs.Mode(), gs.Height()
	for i := range modes {
		if modes[i].mode == 0 {
			modes[i].mode = baseMode
		}
		if modes[i].height == 0 {
			modes[i].height = baseH
		} else if modes[i].height == -2 {
			modes[i].height = baseH / 2
		}
	}
	gskit.InitScreen(gs)
	frameH = gs.Height()
	vramScr = gskit.VRAMSize - gskit.VRAMFree(gs)
	gs.SetPrimAlphaEnable(true)
	gskit.SetPrimAlpha(gs, gskit.GS_BLEND_SOURCE_ALPHA, false)

	f12 = gskit.InitFontFromMemory(fonts.UI12)
	f13 = gskit.InitFontFromMemory(fonts.UI13)
	f14 = gskit.InitFontFromMemory(fonts.UI)
	for _, f := range [3]*gskit.GSFont{f12, f13, f14} {
		f.AddSpacing(-1)
		must(gskit.FontUpload(gs, f))
	}
	fillPattern(patH[:], func(x, y int) bool { return y&1 == 0 })
	fillPattern(patV[:], func(x, y int) bool { return x&1 == 0 })
	fillPattern(patC[:], func(x, y int) bool { return (x+y)&1 == 0 })
	texH = gskit.NewTexture(64, 64, gskit.GS_PSM_CT32, gskit.GS_FILTER_NEAREST)
	texV = gskit.NewTexture(64, 64, gskit.GS_PSM_CT32, gskit.GS_FILTER_NEAREST)
	texC = gskit.NewTexture(64, 64, gskit.GS_PSM_CT32, gskit.GS_FILTER_NEAREST)
	must(texH.Upload(gs, patH[:]))
	must(texV.Upload(gs, patV[:]))
	must(texC.Upload(gs, patC[:]))
	makeSpans(circ[:], 96)
	makeSpans(ell[:], 106)
	vramFree = gskit.VRAMFree(gs)

	region := "ntsc"
	if baseMode == gskit.GS_MODE_PAL {
		region = "pal"
	}
	debug.Serialf("V480 start region=%s default=%dx%d ct16=%d ct24=%d\n", region, frameW, baseH,
		screenBytes(frameW, baseH, gskit.GS_PSM_CT16), screenBytes(frameW, baseH, gskit.GS_PSM_CT24))
	gsvideo.VsyncStart()
	enter(0, false)
	lastTick = ticks.Now()

	var last libpad.ReadResult
	for {
		gskit.SyncFlip(gs)
		gskit.SetActive(gs)
		now := ticks.Now()
		clock += uint64(now - lastTick)
		lastTick = now
		frame++

		if r, ok := pad.Read(); ok {
			switch {
			case r.Cross && !last.Cross:
				request(0)
			case r.Square && !last.Square:
				request(1)
			case r.Triangle && !last.Triangle:
				request(2)
			case r.L1 && !last.L1:
				request(3)
			case r.Circle && !last.Circle:
				back()
			case r.Start && !last.Start && pending:
				pending = false
				safe = cur
				debug.Serialf("V480 keep mode=%s\n", modes[cur].name)
			}
			last = r
		}
		if pending && clock >= until {
			pending = false
			debug.Serialf("V480 revert from=%s to=%s\n", modes[cur].name, modes[safe].name)
			switchTo(safe)
		}
		measure()
		draw()
		gskit.QueueExec(gs)
	}
}

func screenBytes(w, h, psm int) int {
	z := gskit.GS_PSM_CT16 // gsKit takes the non-S 16-bit Z with CT16
	if psm != gskit.GS_PSM_CT16 {
		z = gskit.GS_PSMZ_16S
	}
	return 2*gskit.TextureSize(w, h, psm) + gskit.TextureSize(w, h, z)
}

// request switches to mode i; the mode stays only after Start.
func request(i int) {
	if i == cur {
		return
	}
	if !pending {
		safe = cur
	}
	switchTo(i)
	pending = true
	until = clock + safetySecs*ticks.Hz
}

func back() {
	i := prev
	if pending {
		i = safe
		pending = false
	}
	if i != cur {
		switchTo(i)
		if cur == i {
			safe = i
		}
	}
}

func switchTo(i int) {
	prev = cur
	enter(i, true)
}

// enter sets mode i: the video mode and frame buffer size, a new
// InitScreen, and everything in VRAM again.
func enter(i int, reinit bool) {
	m := &modes[i]
	cur = i
	if reinit {
		gsvideo.VsyncStop()
		gs.SetMode(m.mode)
		gs.SetInterlace(m.interlace)
		gs.SetField(m.field)
		gs.SetWidth(frameW)
		gs.SetHeight(m.height)
		gskit.InitScreen(gs)
		gs.SetPrimAlphaEnable(true)
		gskit.SetPrimAlpha(gs, gskit.GS_BLEND_SOURCE_ALPHA, false)
		vramScr = gskit.VRAMSize - gskit.VRAMFree(gs)
		for _, f := range [3]*gskit.GSFont{f12, f13, f14} {
			must(f.Reupload(gs))
		}
		must(texH.Reupload(gs))
		must(texV.Reupload(gs))
		must(texC.Reupload(gs))
		vramFree = gskit.VRAMFree(gs)
		gsvideo.VsyncStart()
	}
	frameH = gs.Height()
	display = gs.Display()
	vpsMark, modeSet = false, false
	enterFrame, enterClock = frame, clock
	winClock, winVsync, winFrame = clock, gsvideo.VsyncCount(), frame
	vpsLive, fpsLive, dropped = 0, 0, 0
	debug.Serialf("V480 enter mode=%s w=%d h=%d interlace=%d field=%d gsmode=%#x start=%d,%d mag=%d,%d dw=%d dh=%d vram=%d free=%d ct24=%d\n",
		m.name, gs.Width(), frameH, gs.Interlace(), gs.Field(), gs.Mode(),
		display.StartX, display.StartY, display.MagH, display.MagV, display.DW, display.DH, vramScr, vramFree,
		screenBytes(frameW, frameH, gskit.GS_PSM_CT24))
}

// measure keeps the vsync and frame rates: a live value over the last
// second, and the mode's marker over measureSecs after the picture settled.
func measure() {
	if clock-winClock >= ticks.Hz {
		dt := clock - winClock
		dv := gsvideo.VsyncCount() - winVsync
		df := frame - winFrame
		vpsLive = int(uint64(dv) * 100 * ticks.Hz / dt)
		fpsLive = int(uint64(df) * 100 * ticks.Hz / dt)
		dropped = int(dv) - int(df)
		winClock, winVsync, winFrame = clock, gsvideo.VsyncCount(), frame
	}
	// the first frames after a switch are not counted
	if !modeSet && frame-enterFrame >= settleFrames {
		modeClock, modeVs, modeFr, modeSet = clock, gsvideo.VsyncCount(), frame, true
	}
	if modeSet && !vpsMark && clock-modeClock >= measureSecs*ticks.Hz {
		dt := clock - modeClock
		dv := gsvideo.VsyncCount() - modeVs
		df := frame - modeFr
		vps := int(uint64(dv) * 100 * ticks.Hz / dt)
		fps := int(uint64(df) * 100 * ticks.Hz / dt)
		m := &modes[cur]
		debug.Serialf("V480 mode=%s w=%d h=%d interlace=%d field=%d vps=%d.%02d fps=%d.%02d vsyncs=%d frames=%d vram=%d free=%d\n",
			m.name, gs.Width(), frameH, gs.Interlace(), gs.Field(), vps/100, vps%100, fps/100, fps%100, dv, df, vramScr, vramFree)
		vpsMark = true
	}
}

func draw() {
	h := float32(frameH) // frame buffer lines
	vscale = 1
	if modes[cur].interlace == gskit.GS_INTERLACED && modes[cur].field == gskit.GS_FRAME {
		vscale = 0.5 // frame mode: a field's worth of lines in the buffer
	}
	ch := h / vscale // the card's height in its own 1:1 lines
	gskit.Clear(gs, 0x10, 0x18, 0x30, 0x80, 0)
	// edges, ticks and corners are drawn in frame buffer pixels
	raw(0, 0, frameW, 1, white)
	raw(0, h-1, frameW, h, white)
	raw(0, 0, 1, h, white)
	raw(frameW-1, 0, frameW, h, white)
	raw(2, 2, 22, 22, rgb(0xFF, 0x30, 0x30))
	raw(frameW-22, 2, frameW-2, 22, rgb(0x30, 0xFF, 0x30))
	raw(2, h-22, 22, h-2, rgb(0x40, 0x60, 0xFF))
	raw(frameW-22, h-22, frameW-2, h-2, rgb(0xFF, 0xE0, 0x30))
	for x := float32(32); x < frameW-32; x += 16 {
		n := float32(5)
		if int(x)%64 == 0 {
			n = 12
		}
		raw(x, 1, x+1, 1+n, grey)
		raw(x, h-1-n, x+1, h-1, grey)
	}
	for y := float32(32); y < h-32; y += 16 {
		n := float32(5)
		if int(y)%64 == 0 {
			n = 12
		}
		raw(1, y, 1+n, y+1, grey)
		raw(frameW-1-n, y, frameW-1, y+1, grey)
	}
	raw(frameW/2-20, h/2, frameW/2+21, h/2+1, grey)
	raw(frameW/2, h/2-20, frameW/2+1, h/2+21, grey)
	h = ch

	// header and legend
	text(f14, 30, 6, 3, white, "ps2go video480p test card")
	text(f12, 30, 24, 3, rgb(0xC0, 0xE0, 0xFF),
		"\x82 480i field   \x83 480i frame   \x80 480p   \x88 448p in 480p   \x81 back   \x8c keep")

	// round or not: pixels, pixels with the 10:11 pixel aspect undone, square
	for i := range circ {
		s := circ[i]
		rect(24+float32(s.x0), 46+float32(i), 24+float32(s.x1), 47+float32(i), 2, rgb(0x40, 0xE0, 0x60))
	}
	for i := range ell {
		s := ell[i]
		rect(140+float32(s.x0), 46+float32(i), 140+float32(s.x1), 47+float32(i), 2, rgb(0xFF, 0xA0, 0x30))
	}
	rect(272, 46, 272+96, 46+96, 2, rgb(0x40, 0x90, 0xFF))
	text(f12, 24, 144, 3, white, "circle 96x96")
	text(f12, 140, 144, 3, white, "ellipse 106x96")
	text(f12, 272, 144, 3, white, "square 96x96")

	// 1 px patterns at 1:1
	pattern(texH, 392, 46)
	pattern(texV, 468, 46)
	pattern(texC, 544, 46)
	text(f12, 392, 112, 3, white, "h-lines")
	text(f12, 468, 112, 3, white, "v-lines")
	text(f12, 544, 112, 3, white, "checker")

	// colour bars and ramps
	bars := [8][3]uint8{{255, 255, 255}, {255, 255, 0}, {0, 255, 255}, {0, 255, 0}, {255, 0, 255}, {255, 0, 0}, {0, 0, 255}, {0, 0, 0}}
	for i, b := range bars {
		x := float32(16 + i*76)
		rect(x, 164, x+76, 188, 2, rgb(b[0], b[1], b[2]))
	}
	ramp(16, 192, 208)
	text(f12, 20, 193, 3, white, "ramp, no dither")
	gsvideo.QueueReg(gs, gsreg.DIMX, gsreg.Dither(ditherMatrix))
	gsvideo.QueueReg(gs, gsreg.DTHE, gsreg.Bool(true))
	ramp(16, 210, 226)
	gsvideo.QueueReg(gs, gsreg.DTHE, gsreg.Bool(false))
	text(f12, 20, 211, 3, white, "ramp, game dither matrix")

	// text samples
	text(f12, 24, 232, 3, white, "12 px: The quick brown fox jumps over the lazy dog 0123456789")
	text(f12, 24, 246, 3, white, "Mixed Case: Poring Lv 12  HP 1,234/5,678  SP 98/120  Zeny 1,234,567")
	text(f12, 24, 260, 3, white, "\x82 OK  \x81 Back  \x80 Menu  \x83 Cart  \x88 L1 \x89 L2 \x8a R1 \x8b R2  \x8c Start \x8d Select  \x84\x85\x86\x87")
	text(f13, 24, 274, 3, white, "13 px: The quick brown fox jumps over the lazy dog 0123456789")
	text(f14, 24, 289, 3, white, "14 px: The quick brown fox jumps over the lazy dog 0123456789")

	// status
	m := &modes[cur]
	stat[0].reset().s(m.name).s(" ").i(gs.Width()).s("x").i(frameH).s("  int=").i(gs.Interlace()).s(" field=").i(gs.Field()).
		s("  vsync ").c(vpsLive).s("/s  frames ").c(fpsLive).s("/s  dropped ").i(dropped)
	stat[1].reset().s("display x=").i(display.StartX).s(" y=").i(display.StartY).s(" magh=").i(display.MagH).
		s(" magv=").i(display.MagV).s(" dw=").i(display.DW).s(" dh=").i(display.DH)
	stat[2].reset().s("VRAM screen ").i(vramScr / 1024).s(" KB (2 buffers + Z)  after fonts and patterns ").i(vramFree / 1024).s(" KB free")
	stat[3].reset().s("the game's screen is ").i(gameScreenKB).s(" KB: ")
	if d := vramScr/1024 - gameScreenKB; d > 0 {
		stat[3].s("+").i(d).s(" KB taken from its textures")
	} else if d < 0 {
		stat[3].i(d).s(" KB")
	} else {
		stat[3].s("no change")
	}
	for i := range stat {
		text(f12, 24, float32(314+i*14), 3, rgb(0xFF, 0xF0, 0x80), stat[i].str())
	}

	// moving bar, 4 px a frame, and the counter
	by := h - 64
	rect(16, by, 624, by+16, 2, rgb(0x20, 0x28, 0x40))
	x := float32(16 + int(frame*4)%(608-24))
	rect(x, by, x+24, by+16, 3, white)
	counter.reset().s("frame ").i(int(frame)).s("   mode time ").i(int((clock - enterClock) / ticks.Hz)).s(" s")
	text(f12, 24, h-44, 3, white, counter.str())

	// the safety prompt
	if pending {
		left := int((until-clock)/ticks.Hz) + 1
		rect(24, h-30, 616, h-6, 4, rgb(0xC0, 0x10, 0x10))
		banner.reset().s("Press Start within ").i(safetySecs).s(" s to keep this mode (").i(left).s(")")
		text(f14, 36, h-28, 5, white, banner.str())
	} else {
		text(f12, 24, h-28, 3, grey, "kept. Circle goes back, the buttons above switch.")
	}
}

// vscale shrinks the card vertically for a frame buffer of half height.
var vscale float32 = 1

func rect(x1, y1, x2, y2 float32, z int, c uint64) {
	gskit.PrimSprite(gs, x1, y1*vscale, x2, y2*vscale, z, c)
}

// raw draws in frame buffer pixels.
func raw(x1, y1, x2, y2 float32, c uint64) { gskit.PrimSprite(gs, x1, y1, x2, y2, 2, c) }

func text(f *gskit.GSFont, x, y float32, z int, c uint64, s string) {
	gskit.FontPrintXY(gs, f, x, y*vscale, z, 1, vscale, c, s)
}

func pattern(t *gskit.GSTexture, x, y float32) {
	gskit.PrimSpriteTexture3D(gs, t, x, y*vscale, 2, 0, 0, x+64, (y+64)*vscale, 2, 64, 64, gskit.GS_SETREG_RGBAQ(0x80, 0x80, 0x80, 0x80, 0))
}

func ramp(x, y1, y2 float32) {
	gskit.PrimQuadGouraud(gs, x, y1*vscale, 624, y1*vscale, x, y2*vscale, 624, y2*vscale, 2, black, white, black, white)
}
