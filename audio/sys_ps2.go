//go:build ps2

package audio

/*
#include <stdint.h>
int ps2go_aud_boot(int rate);
int ps2go_aud_feed_start(int16_t *pcm, int log2frames, int prio);
void ps2go_aud_feed_stop(void);
int ps2go_aud_feed_alive(void);
int ps2go_aud_feed_err(void);
void ps2go_aud_feed_on(int on);
uint32_t ps2go_aud_ring_rd(void);
uint32_t ps2go_aud_ring_wr(void);
void ps2go_aud_ring_commit(uint32_t wr);
uint32_t ps2go_aud_ring_flush(void);
uint32_t ps2go_aud_underruns(void);
uint32_t ps2go_aud_fed(void);
uint32_t ps2go_aud_wakes(void);
int ps2go_aud_available(void);
int ps2go_aud_set_volume(int v);
int ps2go_aud_voice_vol(int ch, int l, int r);
int ps2go_spu_boot(int size);
int ps2go_spu_trans(const void *data, int size, int spu_addr);
int ps2go_spu_trans_done(void);
int ps2go_spu_play(int ch, int spu_addr, int pitch, int l, int r);
int ps2go_aud_prio(int feeder);
*/
import "C"

import (
	"unsafe"

	"github.com/rgsilva/ps2go/iop"
	"github.com/rgsilva/ps2go/sifrpc"
	"github.com/rgsilva/ps2go/ticks"
)

func sysModules() error {
	if _, err := sifrpc.LoadModuleBuffer(iop.Libsd); err != nil {
		return err
	}
	if _, err := sifrpc.LoadModuleBuffer(iop.Audsrv); err != nil {
		return err
	}
	_, err := sifrpc.LoadModuleBuffer(iop.Sdrdrv)
	return err
}

func sysGeneration() int { return sifrpc.Generation() }

func sysBoot(rate int) int { return int(C.ps2go_aud_boot(C.int(rate))) }

func sysFeedStart(ring []int16, log2 int, prio int) int {
	return int(C.ps2go_aud_feed_start((*C.int16_t)(unsafe.Pointer(&ring[0])), C.int(log2), C.int(prio)))
}
func sysFeedStop()       { C.ps2go_aud_feed_stop() }
func sysFeedAlive() bool { return C.ps2go_aud_feed_alive() != 0 }
func sysFeedErr() int    { return int(C.ps2go_aud_feed_err()) }
func sysFeedOn(on bool) {
	v := 0
	if on {
		v = 1
	}
	C.ps2go_aud_feed_on(C.int(v))
}
func sysRingRd() uint32            { return uint32(C.ps2go_aud_ring_rd()) }
func sysRingCommit(wr uint32)      { C.ps2go_aud_ring_commit(C.uint32_t(wr)) }
func sysRingFlush() uint32         { return uint32(C.ps2go_aud_ring_flush()) }
func sysUnderruns() uint32         { return uint32(C.ps2go_aud_underruns()) }
func sysFed() uint32               { return uint32(C.ps2go_aud_fed()) }
func sysSetVolume(v int) int       { return int(C.ps2go_aud_set_volume(C.int(v))) }
func sysVoiceVol(ch, l, r int) int { return int(C.ps2go_aud_voice_vol(C.int(ch), C.int(l), C.int(r))) }
func sysSpuBoot(size int) int      { return int(C.ps2go_spu_boot(C.int(size))) }

// sysTrans copies data (16-byte aligned, a multiple of 16 bytes) to the IOP
// and starts its DMA to SPU RAM at addr.
func sysTrans(data []byte, addr int) int {
	return int(C.ps2go_spu_trans(unsafe.Pointer(&data[0]), C.int(len(data)), C.int(addr)))
}
func sysTransDone() int { return int(C.ps2go_spu_trans_done()) }
func sysPlayAt(ch, addr, pitch, l, r int) int {
	return int(C.ps2go_spu_play(C.int(ch), C.int(addr), C.int(pitch), C.int(l), C.int(r)))
}

var (
	lastTicks uint32
	clockUS   uint64
	clockRem  uint64
)

// sysNowUS is a monotonic microsecond clock built from the EE cycle counter.
func sysNowUS() int64 {
	t := ticks.Now()
	d := uint64(t - lastTicks)
	lastTicks = t
	clockRem += d
	us := clockRem * 1000 / (ticks.Hz / 1000)
	clockUS += us
	clockRem -= us * (ticks.Hz / 1000) / 1000
	return int64(clockUS)
}

func sysPrio(feeder bool) int {
	f := 0
	if feeder {
		f = 1
	}
	return int(C.ps2go_aud_prio(C.int(f)))
}
