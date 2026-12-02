//go:build !ps2

package audio

// Host backend for the unit tests: SPU RAM as a byte array written by the
// upload calls (whole 64-byte blocks, finished after a number of polls), a
// play log, and a clock the tests move.

var fake = struct {
	gen       int
	now       int64
	spu       []byte
	busy      [24]bool
	plays     []fakePlay
	vols      [24][2]int
	transFail bool
	transWait int // polls before an upload is done
	trans     struct {
		on         bool
		addr, left int
		data       []byte
	}
	transN int // uploads started
	ring   []int16
	rd, wr uint32
	bvol   int
}{}

type fakePlay struct{ ch, addr, pitch int }

func sysModules() error    { return nil }
func sysGeneration() int   { return fake.gen }
func sysBoot(rate int) int { return 0 }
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
	fake.trans.on = false
	return 0
}

func sysTrans(data []byte, addr int) int {
	if fake.transFail || fake.trans.on || len(data)%16 != 0 || len(data) > LoadChunk {
		return -1
	}
	fake.trans.on, fake.trans.addr, fake.trans.left = true, addr, fake.transWait
	fake.trans.data = append(fake.trans.data[:0], data...)
	for len(fake.trans.data)%64 != 0 {
		fake.trans.data = append(fake.trans.data, 0xee) // stale staging bytes
	}
	fake.transN++
	return 0
}

func sysTransDone() int {
	if !fake.trans.on {
		return 1
	}
	if fake.trans.left > 0 {
		fake.trans.left--
		return 0
	}
	copy(fake.spu[fake.trans.addr:], fake.trans.data)
	fake.trans.on = false
	return 1
}

func sysVoiceVol(ch, l, r int) int { fake.vols[ch] = [2]int{l, r}; return 0 }

func sysPlayAt(ch, addr, pitch, l, r int) int {
	if ch < 0 || ch > 23 || fake.busy[ch] {
		return -7
	}
	fake.vols[ch] = [2]int{l, r}
	fake.plays = append(fake.plays, fakePlay{ch, addr, pitch})
	return ch
}

func sysNowUS() int64 { return fake.now }

func sysPrio(feeder bool) int { return 0 }
