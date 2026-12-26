package audio

import (
	"bytes"
	"math/rand"
	"os"
	"testing"

	"github.com/rgsilva/ps2go/audio/snd"
	"github.com/rgsilva/ps2go/fio"
)

func blobOf(n int) []byte {
	return snd.Blob(snd.Sound{Name: "x.wav", Rate: 22050, PCM: make([]int16, n)})
}

// noisy is a sound whose ADPCM differs from every other's (seeded).
func noisy(name string, frames int, seed int64) snd.Sound {
	r := rand.New(rand.NewSource(seed))
	pcm := make([]int16, frames)
	for i := range pcm {
		pcm[i] = int16(r.Intn(20000) - 10000)
	}
	return snd.Sound{Name: name, Rate: 22050, PCM: pcm}
}

func setup(t *testing.T, budget int) *Cache {
	fake.plays, fake.now = nil, 1000000
	fake.busy = [24]bool{}
	fake.transWait, fake.transFail, fake.transN, fake.frees = 0, false, 0, 0
	fio.HostReadDelay = 1
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	return NewCache(budget)
}

func writeBank(t *testing.T, sounds []snd.Sound) *Bank {
	path := t.TempDir() + "/t.snd"
	if err := os.WriteFile(path, snd.BuildBank(sounds), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := OpenBank("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// frame is one game frame of the loader: Update, Collect, StartRead.
func frame(c *Cache) {
	Update()
	c.Collect()
	c.StartRead()
}

// checkSPU verifies the cache's books against the fake audsrv: its copy of
// the sample list is audsrv's list (same samples, order and addresses),
// resident samples hold their bank data, nothing overlaps, live adds up.
func checkSPU(t *testing.T, c *Cache, data [][]byte) {
	t.Helper()
	live, last, k := 0, c.base, 0
	for _, si := range c.at {
		e := &c.ents[si]
		if e.addr < last || e.addr%spuAlign != 0 || e.addr+span(e.size) > c.end || !e.held {
			t.Fatalf("sample at %#x (size %d) overlaps or leaves the region (last end %#x)", e.addr, e.size, last)
		}
		last = e.addr + span(e.size)
		live += span(e.size)
		if e.loading {
			continue
		}
		if k >= len(fake.list) || fake.list[k].id != int(e.aid) || fake.list[k].addr != e.addr {
			t.Fatalf("list copy differs from audsrv at %d: %+v vs aid %d addr %#x", k, fake.list, e.aid, e.addr)
		}
		k++
		if e.res && data != nil {
			want := data[e.idx]
			if !bytes.Equal(fake.spu[e.addr:e.addr+e.size], want) {
				t.Fatalf("sound %d at %#x: SPU RAM differs from its data", e.idx, e.addr)
			}
		}
	}
	if k != len(fake.list) {
		t.Fatalf("audsrv holds %d samples, the copy %d", len(fake.list), k)
	}
	if live != c.live {
		t.Fatalf("live %d, samples add to %d", c.live, live)
	}
	for i := range c.ents {
		if e := &c.ents[i]; e.held != c.holds(i) || e.res && !e.held || e.doomed && !e.held {
			t.Fatalf("entry %d res=%v held=%v doomed=%v but in the address list=%v", i, e.res, e.held, e.doomed, c.holds(i))
		}
	}
}

// dataOf is the ADPCM data of each sound.
func dataOf(sounds []snd.Sound) [][]byte {
	d := make([][]byte, len(sounds))
	for i := range sounds {
		d[i] = snd.Blob(sounds[i])[snd.BlobHeader:]
	}
	return d
}

func (c *Cache) holds(s int) bool {
	for _, si := range c.at {
		if int(si) == s {
			return true
		}
	}
	return false
}

// A sound that does not fit flushes every sample above the first one that
// may not go; the new sound then sits at the bottom.
func TestFlushWhenFull(t *testing.T) {
	c := setup(t, 3*span(len(blobOf(28*64))-snd.BlobHeader))
	ids := make([]SoundID, 5)
	for i := range ids {
		ids[i] = c.AddBlob("s", blobOf(28*64), 22050, 28*64)
	}
	for i := 0; i < 3; i++ {
		if err := c.Preload(ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Preload(ids[3]); err != nil {
		t.Fatal(err)
	}
	if c.Resident(ids[0]) || c.Resident(ids[1]) || c.Resident(ids[2]) || !c.Resident(ids[3]) {
		t.Fatal("flush left samples")
	}
	if c.evict != 3 || c.flushes != 1 || fake.frees != 3 || c.ents[ids[3]].addr != c.base {
		t.Fatalf("evictions %d flushes %d frees %d; the new sound at %#x", c.evict, c.flushes, fake.frees, c.ents[ids[3]].addr)
	}
	checkSPU(t, c, nil)
}

// A sample that plays stays with everything below it; the flush takes only
// what is above.
func TestFlushKeepsPlayingBelow(t *testing.T) {
	sz := span(len(blobOf(28*64)) - snd.BlobHeader)
	c := setup(t, 3*sz)
	ids := make([]SoundID, 4)
	for i := range ids {
		ids[i] = c.AddBlob("s", blobOf(28*64), 22050, 28*64)
		if i < 3 {
			c.Preload(ids[i])
		}
	}
	if !c.Play(ids[0], 1, 0).Valid() {
		t.Fatal("play")
	}
	if err := c.Preload(ids[3]); err != nil {
		t.Fatal(err)
	}
	if !c.Resident(ids[0]) || c.Resident(ids[1]) || c.Resident(ids[2]) || c.ents[ids[3]].addr != c.base+sz || c.evict != 2 {
		t.Fatalf("resident %v %v %v, new at %#x, evictions %d", c.Resident(ids[0]), c.Resident(ids[1]), c.Resident(ids[2]), c.ents[ids[3]].addr, c.evict)
	}
	checkSPU(t, c, nil)
}

// An upload a play waits for that finds the top taken by a sample that
// plays waits 100 ms, then silences that voice and flushes; one that finds
// a pinned sample in the way is dropped once no play waits for it.
func TestRoomWait(t *testing.T) {
	sz := span(len(blobOf(28*64)) - snd.BlobHeader)
	for _, pin := range []bool{false, true} {
		c := setup(t, 2*sz)
		a := c.AddBlob("a", blobOf(28*64), 22050, 28*64)
		long := c.AddBlob("l", blobOf(28*64), 22050, 28*64*400)
		d := c.AddBlob("d", blobOf(28*64), 22050, 28*64)
		c.Preload(a)
		if pin {
			c.Pin(long)
		} else {
			c.Preload(long)
		}
		v := c.Play(long, 1, 0)
		c.Play(d, 1, 0)
		frames := 0
		for ; frames < 300 && c.PrefetchBusy(); frames++ {
			frame(c)
			fake.now += 16000
		}
		switch {
		case !pin && (!c.Resident(d) || c.stolen != 1 || fake.vols[v.ch] != [2]int{0, 0} || c.Resident(long) || frames > 10):
			t.Fatalf("steal: d resident %v stolen %d vols %v frames %d", c.Resident(d), c.stolen, fake.vols[v.ch], frames)
		case pin && (c.Resident(d) || c.qlost != 1 || !c.Resident(long) || c.stolen != 0 || frames > 20):
			t.Fatalf("pinned: d resident %v lost %d stolen %d frames %d", c.Resident(d), c.qlost, c.stolen, frames)
		}
		checkSPU(t, c, nil)
		fake.list = fake.list[:0]
	}
}

// A request no play waits for (Request, Prefetch) never flushes: it is
// dropped when the budget is full.
func TestRequestDoesNotFlush(t *testing.T) {
	sz := span(len(blobOf(28*64)) - snd.BlobHeader)
	c := setup(t, 2*sz)
	ids := make([]SoundID, 3)
	for i := range ids {
		ids[i] = c.AddBlob("s", blobOf(28*64), 22050, 28*64)
	}
	c.Preload(ids[0])
	c.Preload(ids[1])
	c.Request(ids[2])
	for i := 0; i < 20 && c.PrefetchBusy(); i++ {
		frame(c)
		fake.now += 16000
	}
	if c.Resident(ids[2]) || !c.Resident(ids[0]) || !c.Resident(ids[1]) || c.flushes != 0 || c.qlost != 1 {
		t.Fatalf("request flushed: flushes %d lost %d", c.flushes, c.qlost)
	}
	checkSPU(t, c, nil)
}

// Flush drops what lies above the pinned sounds and the one that plays.
func TestFlush(t *testing.T) {
	c := setup(t, 0)
	ids := make([]SoundID, 5)
	for i := range ids {
		ids[i] = c.AddBlob("s", blobOf(28*64), 22050, 28*64)
	}
	c.Pin(ids[0])
	for _, id := range ids[1:] {
		c.Preload(id)
	}
	c.Play(ids[2], 1, 0)
	if n := c.Flush(); n != 2 || !c.Resident(ids[0]) || !c.Resident(ids[1]) || !c.Resident(ids[2]) || c.Resident(ids[3]) || c.Resident(ids[4]) {
		t.Fatalf("flush took %d", n)
	}
	fake.now += 10000000
	if n := c.Flush(); n != 2 || c.Resident(ids[1]) || !c.Resident(ids[0]) || c.top() != c.base+span(c.ents[ids[0]].size) {
		t.Fatalf("second flush took %d", n)
	}
	checkSPU(t, c, nil)
}

// A freed sample in the middle leaves a hole audsrv does not reuse; once the
// samples above it go too, the next sample lands where it was.
func TestTopReclaim(t *testing.T) {
	big := 28 * 3000
	c := setup(t, 0)
	ids := make([]SoundID, 4)
	for i := range ids {
		ids[i] = c.AddBlob("s", blobOf(big), 22050, big)
	}
	for i := 0; i < 3; i++ {
		if err := c.Preload(ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	a1, a2 := c.ents[ids[1]].addr, c.ents[ids[2]].addr
	c.Free(ids[1])
	if err := c.Preload(ids[3]); err != nil {
		t.Fatal(err)
	}
	if c.ents[ids[3]].addr != a2+span(c.ents[ids[2]].size) {
		t.Fatalf("sample after a hole at %#x", c.ents[ids[3]].addr)
	}
	checkSPU(t, c, nil)
	c.Free(ids[3])
	c.Free(ids[2])
	if err := c.Preload(ids[1]); err != nil {
		t.Fatal(err)
	}
	if c.ents[ids[1]].addr != a1 || c.evict != 0 || c.reloads != 1 {
		t.Fatalf("reload at %#x, want %#x; evictions %d", c.ents[ids[1]].addr, a1, c.evict)
	}
	checkSPU(t, c, nil)
}

func TestVoicesAndPan(t *testing.T) {
	c := setup(t, 0)
	id := c.AddBlob("a", blobOf(28*2000), 22050, 28*2000)
	c.Preload(id)
	n := 0
	for i := 0; i < 30; i++ {
		if c.Play(id, 1, -1).Valid() {
			n++
		}
	}
	if n != Voices {
		t.Fatalf("%d voices, want %d", n, Voices)
	}
	if fake.vols[1][0] < 16000 || fake.vols[1][1] > 100 {
		t.Fatalf("hard left volumes %v", fake.vols[1])
	}
	if p := fake.plays[0]; p.addr != c.ents[id].addr || p.pitch != int(snd.Pitch(22050)) {
		t.Fatalf("play %+v", p)
	}
	c.Play(id, 1, 0)
	fake.now += 10000000
	v := c.Play(id, 1, 0)
	if !v.Valid() || fake.vols[v.ch][0] != fake.vols[v.ch][1] {
		t.Fatalf("center %v", fake.vols[v.ch])
	}
}

// A play of a sound not in SPU RAM never reads at once: it is counted as
// skipped, uploaded in steps (reads through StartRead, one load at the end)
// and played late when the upload ends in time.
func TestPlayMissIsAsync(t *testing.T) {
	setup(t, 0)
	sounds := []snd.Sound{noisy("a.wav", 28*100, 1), noisy("big.wav", 28*9000, 2), noisy("c.wav", 28*50, 3)}
	b := writeBank(t, sounds)
	data := dataOf(sounds)
	c := NewBankCache(0, b, 8)
	fake.transWait = 2
	w0 := fio.HostWaits()
	if c.Play(1, 1, 0.5).Valid() || c.Resident(1) || len(fake.plays) != 0 {
		t.Fatal("a miss played or loaded at once")
	}
	if c.skipped != 1 || !c.PrefetchBusy() || !c.Waiting() {
		t.Fatalf("skipped %d busy %v", c.skipped, c.PrefetchBusy())
	}
	steps := 0
	for ; !c.Resident(1) && steps < 200; steps++ {
		frame(c)
		fake.now += 16000
	}
	chunks := (snd.BlobHeader + c.ents[c.ref(1)].size + LoadChunk - 1) / LoadChunk
	if !c.Resident(1) || fake.transN != 1 || fio.HostWaits() != w0 {
		t.Fatalf("resident %v, %d loads, waits %d", c.Resident(1), fake.transN, fio.HostWaits()-w0)
	}
	if steps < chunks {
		t.Fatalf("upload took %d frames for %d chunks: more than one read a frame", steps, chunks)
	}
	// The upload took longer than the late window: the play is lost.
	if c.late != 0 || len(fake.plays) != 0 || c.Waiting() {
		t.Fatalf("late %d plays %d", c.late, len(fake.plays))
	}
	// A short one arrives in time and plays late, once.
	fake.transWait = 0
	c.Play(0, 1, 0)
	c.Play(0, 0.5, 0)
	for i := 0; i < 10 && !c.Resident(0); i++ {
		frame(c)
		fake.now += 16000
	}
	if c.late != 1 || len(fake.plays) != 1 || c.skipped != 3 {
		t.Fatalf("late %d plays %d skipped %d", c.late, len(fake.plays), c.skipped)
	}
	if id, vol, _ := c.TakeLate(); id != 0 || vol != 0.5 {
		t.Fatalf("late play %d vol %v", id, vol)
	}
	if id, _, _ := c.TakeLate(); id != NoSound {
		t.Fatal("a second late play")
	}
	checkSPU(t, c, data)
	s := GetStats()
	if s.Loads != 2 || s.Skipped != 3 || s.Late != 1 || s.SPUUsed != c.live || s.LoadStepMaxUS != 0 {
		t.Fatalf("stats %+v", s)
	}
}

// StartRead leaves a busy file service alone, and a read that was in flight
// when the IOP was reset is thrown away.
func TestReadBusyAndReset(t *testing.T) {
	setup(t, 0)
	sounds := []snd.Sound{noisy("a.wav", 28*100, 1), noisy("b.wav", 28*100, 2)}
	b := writeBank(t, sounds)
	data := dataOf(sounds)
	c := NewBankCache(0, b, 8)
	other := writeBank(t, sounds)
	p := make([]byte, 64)
	if err := other.f.StartRead(p, 0); err != nil {
		t.Fatal(err)
	}
	fio.HostReadDelay = 3
	c.Request(0)
	if c.StartRead() || !c.ld.on {
		t.Fatal("read started while the service was busy (or no upload began)")
	}
	for !func() bool { d, _ := other.f.ReadDone(); return d }() {
	}
	if !c.StartRead() {
		t.Fatal("read not started on a free service")
	}
	c.reset()
	for i := 0; i < 10; i++ {
		frame(c)
	}
	if c.Resident(0) || c.ld.rOn || c.live != 0 {
		t.Fatal("an orphan read was uploaded")
	}
	c.Request(0)
	for i := 0; i < 20 && !c.Resident(0); i++ {
		frame(c)
	}
	if !c.Resident(0) {
		t.Fatal("no upload after the reset")
	}
	checkSPU(t, c, data)
}

// A long run with many sounds of many sizes in a small SPU budget: every
// play plays the right data, samples never overlap, pinned sounds stay,
// playing sounds are never overwritten, and the frame work allocates
// nothing.
func TestChurn(t *testing.T) {
	setup(t, 0)
	r := rand.New(rand.NewSource(7))
	var sounds []snd.Sound
	for i := 0; i < 120; i++ {
		frames := 28 * (20 + r.Intn(1500))
		if i%17 == 0 {
			frames = 28 * 3000 // over LoadChunk
		}
		sounds = append(sounds, noisy("s"+string(rune('A'+i/26))+string(rune('a'+i%26))+".wav", frames, int64(i)))
	}
	b := writeBank(t, sounds)
	data := dataOf(sounds)
	c := NewBankCache(200<<10, b, 64)
	pins := []SoundID{3, 5}
	for _, id := range pins {
		if err := c.Pin(id); err != nil {
			t.Fatal(err)
		}
	}
	pinAt := [2]int{c.ents[c.ref(3)].addr, c.ents[c.ref(5)].addr}
	fake.transWait = 1
	playing := map[int]int{} // SPU address -> sound, while its voice plays
	k := 0
	work := func() {
		k++
		fake.now += 16000
		id := SoundID(r.Intn(len(sounds)))
		if k%5 == 0 {
			id = pins[k%2]
		}
		if v := c.Play(id, 1, 0); v.Valid() {
			p := fake.plays[len(fake.plays)-1]
			want := data[id]
			if !bytes.Equal(fake.spu[p.addr:p.addr+len(want)], want) {
				t.Fatalf("play %d of sound %d at %#x: wrong data", k, id, p.addr)
			}
		}
		if k%3 == 0 {
			c.Request(SoundID(r.Intn(len(sounds))))
		}
		frame(c)
	}
	for i := 0; i < 3000; i++ {
		work()
		if i%50 == 0 {
			checkSPU(t, c, data)
			for _, ch := range c.voices {
				if ch.end > fake.now {
					e := &c.ents[ch.ent]
					if !e.res {
						t.Fatalf("sound %d evicted while it plays", e.sid)
					}
					playing[e.addr] = int(e.sid)
				}
			}
		}
	}
	if c.ents[c.ref(3)].addr != pinAt[0] || c.ents[c.ref(5)].addr != pinAt[1] || !c.Resident(3) || !c.Resident(5) {
		t.Fatal("pinned sounds moved or left")
	}
	if pinAt[0] != c.base {
		t.Fatalf("first pinned sound at %#x, not at the bottom", pinAt[0])
	}
	if c.evict == 0 || c.reloads == 0 || c.loads < 100 || c.late == 0 {
		t.Fatalf("evict %d reloads %d loads %d late %d", c.evict, c.reloads, c.loads, c.late)
	}
	n := testing.AllocsPerRun(500, work)
	if n != 0 {
		t.Fatalf("frame work allocated %v", n)
	}
	checkSPU(t, c, data)
	t.Logf("loads %d reloads %d evictions %d flushes %d stolen %d skipped %d late %d lost %d live %d KB", c.loads, c.reloads, c.evict, c.flushes, c.stolen, c.skipped, c.late, c.qlost, c.live>>10)
}

// A NewCacheN cache allocates nothing after it is made: registration up to
// its size, uploads, evictions and plays.
func TestFixedCacheNoAlloc(t *testing.T) {
	setup(t, 0)
	var sounds []snd.Sound
	for i := 0; i < 40; i++ {
		sounds = append(sounds, snd.Sound{Name: "s" + string(rune('A'+i)) + ".wav", Rate: 22050, PCM: make([]int16, 28*(20+i))})
	}
	b := writeBank(t, sounds)
	c := NewCacheN(4*len(blobOf(28*40)), 32)
	i := 0
	n := testing.AllocsPerRun(1, func() {
		for ; i < 32; i++ {
			if c.RegisterIndex(b, i) != SoundID(i) {
				t.Fatalf("register %d", i)
			}
		}
	})
	if n != 0 {
		t.Fatalf("registration allocated %v", n)
	}
	if c.RegisterIndex(b, 32) != NoSound || c.Register(b, b.Name(33)) != NoSound {
		t.Fatal("registered past the size")
	}
	if string(c.NameBytes(3)) != b.Name(3) || c.Name(3) != b.Name(3) {
		t.Fatal("name")
	}
	k := 0
	n = testing.AllocsPerRun(50, func() {
		id := SoundID(k % 32)
		k++
		if !c.Resident(id) {
			c.Play(id, 1, 0) // a miss: the upload may flush
			for spin := 0; c.PrefetchBusy(); spin++ {
				if spin > 1000 {
					t.Fatal("prefetch never finished")
				}
				frame(c)
				fake.now += 16000
			}
		}
		fake.now += 10000000
		c.Play(SoundID((k*7)%32), 1, 0)
		c.NameBytes(id)
	})
	if n != 0 {
		t.Fatalf("frame work allocated %v", n)
	}
	if c.evict == 0 {
		t.Fatal("no eviction exercised")
	}
	checkSPU(t, c, nil)
}

// A NewBankCache cache gives its few slots to the bank's sounds on first
// use and allocates nothing after it is made.
func TestBankCacheSlots(t *testing.T) {
	setup(t, 0)
	var sounds []snd.Sound
	for i := 0; i < 40; i++ {
		sounds = append(sounds, noisy("s"+string(rune('a'+i))+".wav", 28*(20+i), int64(i)))
	}
	b := writeBank(t, sounds)
	data := dataOf(sounds)
	c := NewBankCache(0, b, 6)
	if c.Sounds() != 40 || c.Slots() != 0 {
		t.Fatalf("sounds %d slots %d", c.Sounds(), c.Slots())
	}
	if c.RegisterIndex(b, 7) != 7 || c.Register(b, b.Name(9)) != 9 || c.AddBlob("x", blobOf(28), 22050, 28) != NoSound {
		t.Fatal("registration on a bank cache")
	}
	if string(c.NameBytes(3)) != b.Name(3) || c.Name(3) != b.Name(3) || c.Resident(3) {
		t.Fatal("name or residency before use")
	}
	// Six sounds play at once: all slots are busy.
	for i := 0; i < 6; i++ {
		c.Preload(SoundID(i))
		if !c.Play(SoundID(i), 1, 0).Valid() {
			t.Fatalf("play %d", i)
		}
	}
	if c.Preload(6) == nil || c.Resident(6) {
		t.Fatal("a seventh sound took the slot of a playing one")
	}
	fake.now += 10000000
	if c.Preload(6) != nil || !c.Play(6, 1, 0).Valid() || !c.Resident(6) || c.Slots() != 6 {
		t.Fatal("slot not given again after the sounds ended")
	}
	if c.Resident(0) {
		t.Fatal("the least recently used sound kept its slot")
	}
	if !c.Prefetch(20) {
		t.Fatal("prefetch")
	}
	for i := 0; i < 5 && !c.Resident(20); i++ {
		frame(c)
	}
	if !c.Resident(20) {
		t.Fatal("prefetched sound not resident")
	}
	k := 0
	n := testing.AllocsPerRun(50, func() {
		id := SoundID(k % 40)
		k++
		if !c.Resident(id) {
			c.Play(id, 1, 0) // a miss: the upload may flush
			for spin := 0; c.PrefetchBusy(); spin++ {
				if spin > 1000 {
					t.Fatal("prefetch never finished")
				}
				frame(c)
				fake.now += 16000
			}
		}
		fake.now += 10000000
		c.Play(SoundID((k*7)%40), 1, 0)
		c.Free(SoundID((k * 3) % 40))
		c.NameBytes(id)
	})
	if n != 0 {
		t.Fatalf("frame work allocated %v", n)
	}
	seen := 0
	for i := 0; i < 40; i++ {
		if s := c.ref(SoundID(i)); s >= 0 {
			if c.ents[s].sid != SoundID(i) {
				t.Fatalf("slot %d names sound %d, not %d", s, c.ents[s].sid, i)
			}
			seen++
		}
	}
	if seen != 6 {
		t.Fatalf("%d sounds hold slots, want 6", seen)
	}
	checkSPU(t, c, data)
}

// PreloadMany reads the sounds in as few reads as the buffer and the gaps
// allow and uploads them in bank order.
func TestPreloadMany(t *testing.T) {
	setup(t, 0)
	var sounds []snd.Sound
	for i := 0; i < 30; i++ {
		sounds = append(sounds, noisy("s"+string(rune('a'+i))+".wav", 28*(20+i), int64(i)))
	}
	b := writeBank(t, sounds)
	data := dataOf(sounds)
	c := NewBankCache(0, b, 64)
	ids := []SoundID{12, 3, 4, 5, 29, 4, -1, 99, 28}
	buf := make([]byte, 1<<20)
	reads, err := c.PreloadMany(ids, buf[3:])
	if err != nil || reads != 1 {
		t.Fatalf("reads %d err %v", reads, err)
	}
	for _, id := range []SoundID{3, 4, 5, 12, 28, 29} {
		if !c.Resident(id) {
			t.Fatalf("sound %d not resident", id)
		}
	}
	if c.Resident(6) || c.Slots() != 6 {
		t.Fatalf("slots %d", c.Slots())
	}
	if !c.Play(12, 1, 0).Valid() {
		t.Fatal("play")
	}
	checkSPU(t, c, data)
	// A buffer smaller than the run splits it; one smaller than a sound
	// falls back to a plain Preload.
	fake.list = fake.list[:0] // a new cache: audsrv's list as at boot
	c2 := NewBankCache(0, b, 64)
	reads, err = c2.PreloadMany([]SoundID{0, 1, 2, 3}, make([]byte, 1000))
	if err != nil || reads < 2 || !c2.Resident(0) || !c2.Resident(3) {
		t.Fatalf("split: reads %d err %v", reads, err)
	}
	fake.list = fake.list[:0]
	c3 := NewBankCache(0, b, 64)
	if reads, err = c3.PreloadMany([]SoundID{29}, make([]byte, 100)); err != nil || reads != 1 || !c3.Resident(29) {
		t.Fatalf("small buffer: reads %d err %v", reads, err)
	}
	checkSPU(t, c3, data)
}

// Looping sounds are refused: a voice and its sample are taken as free
// after the sound's length, which a loop outlives.
func TestLoopRefused(t *testing.T) {
	setup(t, 0)
	loop := noisy("loop.wav", 28*40, 2)
	loop.Looped = true
	sounds := []snd.Sound{noisy("a.wav", 28*40, 1), loop, noisy("c.wav", 28*40, 3)}
	b := writeBank(t, sounds)
	li, ci := SoundID(b.Find("loop.wav")), SoundID(b.Find("c.wav"))
	c := NewCache(200 << 10)
	if li < 0 || c.Register(b, "loop.wav") != NoSound || c.RegisterIndex(b, int(li)) != NoSound {
		t.Fatal("a looping bank sound registered")
	}
	if c.AddBlob("l", snd.Blob(loop), 22050, 28*40) != NoSound {
		t.Fatal("a looping blob registered")
	}
	if c.Register(b, "a.wav") == NoSound || c.AddBlob("x", blobOf(28), 22050, 28) == NoSound {
		t.Fatal("one-shot sounds refused")
	}
	bc := NewBankCache(0, b, 4)
	if bc.Preload(li) != ErrLoop || bc.Request(li) || bc.Play(li, 1, 0).Valid() || bc.Prefetch(li) {
		t.Fatal("a bank cache took a looping sound")
	}
	if bc.Waiting() || !bc.Request(ci) {
		t.Fatal("queue after the looping sound")
	}
	for i := 0; i < 20 && !bc.Resident(ci); i++ {
		frame(bc)
	}
	if !bc.Resident(ci) || bc.Resident(li) {
		t.Fatal("the queue stopped at the looping sound")
	}
}
