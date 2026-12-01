package gskit

/*
#define _EE
#include <gsKit.h>
#include <dmaKit.h>
#include <kernel.h>
#include <gsInline.h>

static void ps2go_queue_ref(GSGLOBAL *gs, unsigned int addr, int qwc) {
	u64 *p = gsKit_heap_alloc_dma(gs, 1, 16);
	p[0] = DMA_TAG(qwc, 0, DMA_REF, 0, addr, 0);
	p[1] = 0;
}

static void ps2go_flush_dcache(void) { FlushCache(0); }

static void ps2go_gs_wait_finish(void) {
	while (!(*(volatile u64 *)0x12001000 & 2))
		;
}
*/
import "C"

// QueueRefMax is the most quadwords one QueueRef can send.
const QueueRefMax = 0xFFFF

// QueueRef appends a DMA REF tag to the current draw queue: when the queue
// runs, the GIF reads qwc quadwords of GIF packets from the physical
// address addr (16-byte aligned, at most QueueRefMax quadwords) in queue
// order. The memory must hold the packets, written back from the data
// cache, until the queue's DMA has finished.
func QueueRef(g GSGlobal, addr uint32, qwc int) {
	C.ps2go_queue_ref(g.toNative(), C.uint(addr), C.int(qwc))
}

// WaitDMA waits until the GIF DMA channel is idle.
func WaitDMA() {
	C.dmaKit_wait_fast()
}

// WaitFinish waits until the GS has drawn everything the last QueueExec
// sent (the FINISH event gsKit appends to each queue).
func WaitFinish() {
	C.ps2go_gs_wait_finish()
}

// TEX0 is the texture's TEX0 register value: modulated, alpha from the
// texture, CLUT loaded for indexed formats.
func (t *GSTexture) TEX0() uint64 {
	n := t.native
	return uint64(n.Vram/256) | uint64(n.TBW)<<14 | uint64(n.PSM)<<20 |
		uint64(log2ceil(int(n.Width)))<<26 | uint64(log2ceil(int(n.Height)))<<30 |
		1<<34 | uint64(n.VramClut/256)<<37 | uint64(n.ClutPSM)<<51 |
		uint64(n.ClutStorageMode&1)<<55 | 1<<61
}

// TEX1 is the texture's TEX1 register value: its filter for
// magnification and minification; base level only (LCM 1, K 0) or, with
// mip levels (SetMip), the level from Q and K, blended between levels
// (trilinear) with a linear filter.
func (t *GSTexture) TEX1() uint64 {
	f := uint64(t.native.Filter & 1)
	if t.mipN == 0 {
		return 1 | f<<5 | f<<6
	}
	mmin := uint64(2) // NEAREST_MIPMAP_NEAREST
	if f != 0 {
		mmin = 5 // LINEAR_MIPMAP_LINEAR
	}
	return uint64(t.mipN)<<2 | f<<5 | mmin<<6 | t.mipK<<32
}

func log2ceil(v int) int {
	n := 0
	for 1<<n < v {
		n++
	}
	return n
}

// FlushDCache writes the whole EE data cache back to memory, so that DMA
// reads what the CPU wrote.
func FlushDCache() { C.ps2go_flush_dcache() }
