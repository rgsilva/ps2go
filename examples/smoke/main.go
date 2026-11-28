// Smoke program: links every package, loads the pad modules, and draws a
// frame with a sprite and text.
package main

import (
	"github.com/rgsilva/ps2go/debug"
	"github.com/rgsilva/ps2go/dmakit"
	"github.com/rgsilva/ps2go/fonts"
	"github.com/rgsilva/ps2go/gskit"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/iop"
	"github.com/rgsilva/ps2go/libpad"
	_ "github.com/rgsilva/ps2go/ps2net"
	_ "github.com/rgsilva/ps2go/rtc"
	"github.com/rgsilva/ps2go/sifrpc"
	_ "github.com/rgsilva/ps2go/vec"
)

func must(err error) {
	if err != nil {
		panic(err)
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

	gs := gskit.InitGlobal()
	gs.SetPSM(gskit.GS_PSM_CT24)
	gs.SetPSMZ(gskit.GS_PSMZ_16S)
	gs.SetDoubleBuffering(true)
	gs.SetZBuffering(false)
	gskit.InitScreen(gs)
	gs.SetPrimAlphaEnable(true)
	gskit.SetPrimAlpha(gs, gskit.GS_BLEND_SOURCE_ALPHA, false)

	font := gskit.InitFontFromMemory(fonts.Arial)
	must(gskit.FontUpload(gs, font))

	white := gskit.GS_SETREG_RGBAQ(0xFF, 0xFF, 0xFF, 0x80, 0)
	x := float32(288)
	debug.Printf("Smoke start\n")
	for {
		gskit.SyncFlip(gs)
		gskit.SetActive(gs)
		gskit.Clear(gs, 0x10, 0x20, 0x40, 0x80, 0)
		if r, ok := pad.Read(); ok {
			if r.Left {
				x -= 4
			}
			if r.Right {
				x += 4
			}
		}
		gskit.PrimSprite(gs, x, 192, x+64, 256, 1, gskit.GS_SETREG_RGBAQ(0xFF, 0x80, 0x00, 0x80, 0))
		gskit.FontPrint(gs, font, 32, 32, 2, 1, white, "ps2go smoke")
		gskit.QueueExec(gs)
	}
}
