//go:build !ps2

package audio

// Host backend for the unit tests: a model of audsrv's sample list (the
// stack allocation from 0x5010 and its limits) with a clock the tests move.

var fake = struct {
	gen       int
	now       int64
	list      []fakeSample
	busy      [24]bool
	plays     []int
	vols      [24][2]int
	loadFail  bool
	adpcmInit int
	ring      []int16
	rd, wr    uint32
	bvol      int
}{}

type fakeSample struct{ id, addr, size int }

func sysModules() error  { return nil }
func sysGeneration() int { return fake.gen }
func sysBoot(rate int) int {
	fake.list = nil
	return 0
}
func sysFeedStart(ring []int16, log2 int, prio int) int { fake.ring = ring; return 0 }
func sysFeedStop()                                      {}
func sysFeedAlive() bool                                { return true }
func sysFeedErr() int                                   { return 0 }
func sysFeedOn(on bool)                                 {}
func sysRingRd() uint32                                 { return fake.rd }
func sysRingCommit(wr uint32)                           { fake.wr = wr }
func sysUnderruns() uint32                              { return 0 }
func sysFed() uint32                                    { return 0 }
func sysSetVolume(v int) int                            { fake.bvol = v; return 0 }
func sysAdpcmInit() int                                 { fake.list = nil; fake.adpcmInit++; return 0 }

func sysLoad(id int, data []byte) int {
	if fake.loadFail {
		return -4
	}
	addr := 0x5010
	if n := len(fake.list); n > 0 {
		addr = fake.list[n-1].addr + fake.list[n-1].size
	}
	if addr+len(data)-16 > 2097152 {
		return -4
	}
	fake.list = append(fake.list, fakeSample{id, addr, len(data) - 16})
	return 0
}

func sysFree(id int) int {
	for i, s := range fake.list {
		if s.id == id {
			fake.list = append(fake.list[:i], fake.list[i+1:]...)
			break
		}
	}
	return 0
}

func sysVoiceVol(ch, l, r int) int { fake.vols[ch] = [2]int{l, r}; return 0 }

func sysPlay(ch, id int) int {
	if ch < 0 || ch > 23 || fake.busy[ch] {
		return -7
	}
	fake.plays = append(fake.plays, id)
	return ch
}

func sysNowUS() int64 { return fake.now }

func sysPrio(feeder bool) int { return 0 }
