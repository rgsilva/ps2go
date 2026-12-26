//go:build !ps2

package audio

import "encoding/binary"

// Host backend for the unit tests: audsrv's sample list and SPU RAM as a
// byte array written by the loads (whole 64-byte blocks, finished after a
// number of polls), a play log, and a clock the tests move.

var fake = struct {
	gen       int
	now       int64
	spu       []byte
	busy      [24]bool
	plays     []fakePlay
	vols      [24][2]int
	transFail bool
	transWait int // polls before a load is done
	stage     []byte
	big       bool
	list      []fakeSample // audsrv's list, in load order
	load      struct {
		on         bool
		left, size int
		id         int
		res        int
	}
	transN int // loads started
	frees  int
	ring   []int16
	rd, wr uint32
	bvol   int
}{}

type fakePlay struct{ ch, addr, pitch int }

type fakeSample struct{ id, addr, size, pitch int }

const fakeStage = 64 << 10

func sysModules() error    { return nil }
func sysGeneration() int   { return fake.gen }
func sysBoot(rate int) int { fake.list = fake.list[:0]; return 0 }
func sysFeedStart(ring []int16, log2 int, prio int) int {
	fake.ring, fake.rd, fake.wr = ring, 0, 0
	return 0
}
func sysFeedStop()            {}
func sysFeedAlive() bool      { return true }
func sysFeedErr() int         { return 0 }
func sysFeedOn(on bool)       {}
func sysRingRd() uint32       { return fake.rd }
func sysRingCommit(wr uint32) { fake.wr = wr }
func sysRingFlush() uint32    { fake.wr = fake.rd; return fake.rd }
func sysUnderruns() uint32    { return 0 }
func sysFed() uint32          { return 0 }
func sysSetVolume(v int) int  { fake.bvol = v; return 0 }
func sysSpuBoot(size int) int {
	if fake.spu == nil {
		fake.spu = make([]byte, spuEnd)
	}
	fake.stage = make([]byte, size)
	fake.load.on, fake.big = false, false
	return 0
}

func sysStageTake(size int) int {
	if size > len(fake.stage) {
		fake.big = true
	}
	return 0
}

func sysStageRelease() { fake.big = false }

func sysStage(data []byte, off int) int {
	if len(data)%16 != 0 || len(data) > LoadChunk || (!fake.big && off+len(data) > len(fake.stage)) {
		return -32
	}
	for off+len(data) > len(fake.stage) {
		fake.stage = append(fake.stage, 0xee)
	}
	copy(fake.stage[off:], data)
	return 0
}

func sysLoadStart(size, id int) int {
	if fake.transFail || fake.load.on {
		return -37
	}
	fake.load.on, fake.load.left, fake.load.size, fake.load.id = true, fake.transWait, size, id
	fake.transN++
	return 0
}

// sysLoadPoll ends the load as audsrv does: after the list's last sample,
// the data moved in whole 64-byte blocks (stale staging bytes past the end).
func sysLoadPoll() int {
	l := &fake.load
	if !l.on {
		return l.res
	}
	if l.left > 0 {
		l.left--
		return 0
	}
	l.on = false
	for _, s := range fake.list {
		if s.id == l.id {
			l.res = 1
			return 1
		}
	}
	addr := spuBase
	if n := len(fake.list); n > 0 {
		addr = fake.list[n-1].addr + fake.list[n-1].size
	}
	size := l.size - 16
	if addr+size > spuEnd {
		l.res = -4
		return -4
	}
	blocks := (size + 63) &^ 63
	for len(fake.stage) < 16+blocks {
		fake.stage = append(fake.stage, 0xee)
	}
	copy(fake.spu[addr:min(addr+blocks, spuEnd)], fake.stage[16:16+blocks])
	fake.list = append(fake.list, fakeSample{l.id, addr, size, int(binary.LittleEndian.Uint32(fake.stage[8:]))})
	l.res = 1
	return 1
}

func sysFree(id int) int {
	fake.frees++
	for i, s := range fake.list {
		if s.id == id {
			fake.list = append(fake.list[:i], fake.list[i+1:]...)
			break
		}
	}
	return 0
}

func sysVoiceVol(ch, l, r int) int { fake.vols[ch] = [2]int{l, r}; return 0 }

func sysPlay(ch, id, l, r int) int {
	if ch < 0 || ch > 23 || fake.busy[ch] {
		return -7
	}
	for _, s := range fake.list {
		if s.id == id {
			fake.vols[ch] = [2]int{l, r}
			fake.plays = append(fake.plays, fakePlay{ch, s.addr, s.pitch})
			return ch
		}
	}
	return -5
}

func sysNowUS() int64 { return fake.now }

func sysPrio(feeder bool) int { return 0 }
