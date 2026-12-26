//go:build ps2

package audio

/*
#include <stdint.h>
int ps2go_aud_boot_prep(void);
int ps2go_aud_boot_cb(void);
int ps2go_aud_boot_bind(int feed);
int ps2go_aud_boot_init(void);
int ps2go_aud_boot_format(int rate);
int ps2go_aud_boot_adpcm(void);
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
int ps2go_spu_bind(void);
int ps2go_spu_stage(int size);
int ps2go_stage_take(int size);
void ps2go_stage_release(void);
int ps2go_stage_copy(const void *data, int size, int off);
int ps2go_adpcm_load_start(int size, int id);
int ps2go_adpcm_load_poll(void);
int ps2go_adpcm_free(int id);
int ps2go_adpcm_play(int ch, int id, int l, int r);
int ps2go_aud_prio(int feeder);
*/
import "C"

import (
	"unsafe"

	"github.com/rgsilva/ps2go/iop"
	"github.com/rgsilva/ps2go/sifrpc"
	"github.com/rgsilva/ps2go/ticks"
)

// load loads one module from the ELF, or from path when given.
func load(name, path string, data []byte) error {
	step := "load " + name
	if Trace != nil {
		if path != "" {
			step += " from " + path
		} else {
			step += " from ELF (" + itoa(len(data)) + " bytes)"
		}
	}
	trace(step, false, 0)
	var id int
	var err error
	if path != "" {
		id, err = sifrpc.LoadModule(path)
	} else {
		id, err = sifrpc.LoadModuleBuffer(data)
	}
	if err != nil && id >= 0 {
		id = -1
	}
	trace(step, true, id)
	return err
}

func sysModules() error {
	if err := load("libsd", cfg.LibsdPath, iop.Libsd); err != nil {
		return err
	}
	return load("audsrv", "", iop.Audsrv)
}

func sysGeneration() int { return sifrpc.Generation() }

// call runs one traced step; f returns 0 or more on success.
func call(step string, f func() int) int {
	trace(step, false, 0)
	r := f()
	trace(step, true, r)
	return r
}

func sysBoot(rate int) int {
	steps := []struct {
		name string
		f    func() int
	}{
		{"EE: RPC + IOP heap clients", func() int { return int(C.ps2go_aud_boot_prep()) }},
		{"EE: audsrv callback server thread", func() int { return int(C.ps2go_aud_boot_cb()) }},
		{"bind audsrv (main)", func() int { return int(C.ps2go_aud_boot_bind(0)) }},
		{"bind audsrv (feeder)", func() int { return int(C.ps2go_aud_boot_bind(1)) }},
		{"audsrv INIT (sceSdInit, IOP binds back)", func() int { return int(C.ps2go_aud_boot_init()) }},
		{"audsrv SET_FORMAT " + itoa(rate), func() int { return int(C.ps2go_aud_boot_format(C.int(rate))) }},
		{"audsrv INIT_ADPCM", func() int { return int(C.ps2go_aud_boot_adpcm()) }},
	}
	for _, s := range steps {
		if r := call(s.name, s.f); r < 0 {
			return r
		}
	}
	return 0
}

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
func sysSpuBoot(size int) int {
	if r := call("bind audsrv (loads)", func() int { return int(C.ps2go_spu_bind()) }); r < 0 {
		return r
	}
	if r := call("IOP heap: staging "+itoa(size), func() int { return int(C.ps2go_spu_stage(C.int(size))) }); r < 0 {
		return r
	}
	return 0
}

func sysStageTake(size int) int { return int(C.ps2go_stage_take(C.int(size))) }
func sysStageRelease()          { C.ps2go_stage_release() }

// sysStage copies data (16-byte aligned, a multiple of 16 bytes) to the
// upload buffer at off.
func sysStage(data []byte, off int) int {
	if Trace != nil {
		trace("SIF DMA "+itoa(len(data))+" bytes to IOP", false, 0)
	}
	r := int(C.ps2go_stage_copy(unsafe.Pointer(&data[0]), C.int(len(data)), C.int(off)))
	if Trace != nil {
		trace("SIF DMA "+itoa(len(data))+" bytes to IOP", true, r)
	}
	return r
}

func sysLoadStart(size, id int) int {
	if Trace != nil {
		trace("audsrv LOAD_ADPCM "+itoa(size)+" bytes id "+itoa(id), false, 0)
	}
	r := int(C.ps2go_adpcm_load_start(C.int(size), C.int(id)))
	if Trace != nil {
		trace("audsrv LOAD_ADPCM "+itoa(size)+" bytes id "+itoa(id), true, r)
	}
	return r
}

func sysLoadPoll() int   { return int(C.ps2go_adpcm_load_poll()) }
func sysFree(id int) int { return int(C.ps2go_adpcm_free(C.int(id))) }
func sysPlay(ch, id, l, r int) int {
	return int(C.ps2go_adpcm_play(C.int(ch), C.int(id), C.int(l), C.int(r)))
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
