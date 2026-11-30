// Package gsvideo helps with video modes on top of gskit: a vsync counter,
// GS register writes in the draw queue, and a check of the GSGLOBAL layout.
// It is a package of its own so that programs that do not use it (the smoke
// program, the game) do not carry its C code.
package gsvideo

/*
#define _EE
#include <stddef.h>
#include <gsKit.h>
#include <gsInline.h>

// Offsets of the GSGLOBAL fields the Go side reads and writes.
static void ps2go_gs_offsets(unsigned int *o) {
	o[0] = offsetof(GSGLOBAL, Mode);
	o[1] = offsetof(GSGLOBAL, Interlace);
	o[2] = offsetof(GSGLOBAL, Field);
	o[3] = offsetof(GSGLOBAL, Width);
	o[4] = offsetof(GSGLOBAL, Height);
	o[5] = offsetof(GSGLOBAL, StartX);
	o[6] = offsetof(GSGLOBAL, StartY);
	o[7] = offsetof(GSGLOBAL, StartXOffset);
	o[8] = offsetof(GSGLOBAL, StartYOffset);
	o[9] = offsetof(GSGLOBAL, MagH);
	o[10] = offsetof(GSGLOBAL, MagV);
	o[11] = offsetof(GSGLOBAL, DW);
	o[12] = offsetof(GSGLOBAL, DH);
	o[13] = offsetof(GSGLOBAL, PSM);
	o[14] = offsetof(GSGLOBAL, PSMZ);
	o[15] = sizeof(GSGLOBAL);
}

// A GS register write in the current draw queue.
static void ps2go_queue_reg(GSGLOBAL *gs, unsigned int reg, unsigned long long val) {
	u64 *p = gsKit_heap_alloc(gs, 1, 16, GIF_AD);
	p[0] = GIF_TAG_AD(1);
	p[1] = GIF_AD;
	p[2] = val;
	p[3] = reg;
}

static volatile unsigned int ps2go_vsyncs;
static int ps2go_vsync_id = -1;

static int ps2go_vsync_cb(int cause) {
	ps2go_vsyncs++;
	return 0;
}

static void ps2go_vsync_stop(void) {
	if (ps2go_vsync_id >= 0) {
		gsKit_remove_vsync_handler(ps2go_vsync_id);
		ps2go_vsync_id = -1;
	}
}

static void ps2go_vsync_start(void) {
	ps2go_vsync_stop();
	ps2go_vsync_id = gsKit_add_vsync_handler(ps2go_vsync_cb);
}

static unsigned int ps2go_vsync_count(void) { return ps2go_vsyncs; }
*/
import "C"
import (
	"fmt"
	"unsafe"

	"github.com/rgsilva/ps2go/gskit"
)

// CheckLayout compares the offsets cgo gave the GSGLOBAL fields the
// accessors use (modes, display window, formats) with the C compiler's.
func CheckLayout(g gskit.GSGlobal) error {
	var c [16]C.uint
	C.ps2go_gs_offsets(&c[0])
	var s C.struct_gsGlobal
	want := [16]uintptr{
		unsafe.Offsetof(s.Mode), unsafe.Offsetof(s.Interlace), unsafe.Offsetof(s.Field),
		unsafe.Offsetof(s.Width), unsafe.Offsetof(s.Height),
		unsafe.Offsetof(s.StartX), unsafe.Offsetof(s.StartY),
		unsafe.Offsetof(s.StartXOffset), unsafe.Offsetof(s.StartYOffset),
		unsafe.Offsetof(s.MagH), unsafe.Offsetof(s.MagV),
		unsafe.Offsetof(s.DW), unsafe.Offsetof(s.DH),
		unsafe.Offsetof(s.PSM), unsafe.Offsetof(s.PSMZ), unsafe.Sizeof(s),
	}
	names := [16]string{"Mode", "Interlace", "Field", "Width", "Height", "StartX", "StartY",
		"StartXOffset", "StartYOffset", "MagH", "MagV", "DW", "DH", "PSM", "PSMZ", "sizeof"}
	for i := range c {
		if uintptr(c[i]) != want[i] {
			return fmt.Errorf("gskit: GSGLOBAL.%s is at %d in C, %d in Go", names[i], c[i], want[i])
		}
	}
	return nil
}

// QueueReg appends a GS register write (register address, value) to the
// current draw queue, in order with the primitives around it (DIMX, DTHE).
func QueueReg(g gskit.GSGlobal, reg uint8, val uint64) {
	C.ps2go_queue_reg((*C.GSGLOBAL)(g.Native()), C.uint(reg), C.ulonglong(val))
}

// VsyncStart counts vertical sync interrupts (one per field or progressive
// frame) in a C handler; InitScreen masks the interrupt again, so call it
// after each InitScreen. VsyncCount reads the counter.
func VsyncStart() { C.ps2go_vsync_start() }

// VsyncStop removes the handler.
func VsyncStop() { C.ps2go_vsync_stop() }

// VsyncCount is the number of vsyncs counted since the program started.
func VsyncCount() uint32 { return uint32(C.ps2go_vsync_count()) }
