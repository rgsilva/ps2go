package audio

import (
	"os"
	"testing"

	"github.com/rgsilva/ps2go/audio/snd"
)

func blobOf(n int) []byte {
	return snd.Blob(snd.Sound{Name: "x.wav", Rate: 22050, PCM: make([]int16, n)})
}

func setup(t *testing.T, budget int) *Cache {
	fake.list, fake.plays, fake.now = nil, nil, 1000000
	fake.busy = [24]bool{}
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	return NewCache(budget)
}

func TestEvictLRU(t *testing.T) {
	c := setup(t, 3*(len(blobOf(28*64))))
	ids := make([]SoundID, 5)
	for i := range ids {
		ids[i] = c.AddBlob("s", blobOf(28*64), 22050, 28*64)
	}
	for i := 0; i < 3; i++ {
		if err := c.Preload(ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	c.Preload(ids[0]) // 1 is now the least recently used
	if err := c.Preload(ids[3]); err != nil {
		t.Fatal(err)
	}
	if c.Resident(ids[1]) || !c.Resident(ids[0]) || !c.Resident(ids[2]) || !c.Resident(ids[3]) {
		t.Fatal("wrong victim")
	}
	if c.evict != 1 {
		t.Fatalf("evictions %d", c.evict)
	}
}

func TestPlayingIsPinned(t *testing.T) {
	c := setup(t, 2*len(blobOf(28*64)))
	a := c.AddBlob("a", blobOf(28*64), 22050, 28*64)
	b := c.AddBlob("b", blobOf(28*64), 22050, 28*64)
	d := c.AddBlob("d", blobOf(28*64), 22050, 28*64)
	if !c.Play(a, 1, 0).Valid() || !c.Play(b, 1, 0).Valid() {
		t.Fatal("play failed")
	}
	// Both play: nothing can be evicted for d.
	if c.Play(d, 1, 0).Valid() {
		t.Fatal("d played over pinned sounds")
	}
	fake.now += 2000000
	if !c.Play(d, 1, 0).Valid() {
		t.Fatal("d did not play after the others ended")
	}
}

func TestCompaction(t *testing.T) {
	big := 28 * 38000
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
	c.Free(ids[0]) // a hole at the start: audsrv keeps the space
	n := c.AddBlob("n", blobOf(big), 22050, big)
	if err := c.Preload(n); err != nil {
		t.Fatal(err)
	}
	if c.compact != 1 || fake.adpcmInit != 1 {
		t.Fatalf("compactions %d inits %d", c.compact, fake.adpcmInit)
	}
	if !c.Resident(ids[1]) || !c.Resident(ids[2]) || !c.Resident(n) {
		t.Fatal("sounds lost in compaction")
	}
}

func TestVoicesAndPan(t *testing.T) {
	c := setup(t, 0)
	id := c.AddBlob("a", blobOf(28*2000), 22050, 28*2000)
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
	c.Play(id, 1, 0)
	fake.now += 10000000
	v := c.Play(id, 1, 0)
	if !v.Valid() || fake.vols[v.ch][0] != fake.vols[v.ch][1] {
		t.Fatalf("center %v", fake.vols[v.ch])
	}
}

func TestPrefetch(t *testing.T) {
	c := setup(t, 0)
	sounds := []snd.Sound{
		{Name: "a.wav", Rate: 22050, PCM: make([]int16, 28*40)},
		{Name: "b.wav", Rate: 22050, PCM: make([]int16, 28*50)},
		{Name: "big.wav", Rate: 22050, PCM: make([]int16, 28*5000)},
	}
	path := t.TempDir() + "/t.snd"
	if err := os.WriteFile(path, snd.BuildBank(sounds), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := OpenBank("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
	a, bb, big := c.Register(b, "a.wav"), c.Register(b, "b.wav"), c.Register(b, "big.wav")
	if !c.Prefetch(a) || !c.PrefetchBusy() {
		t.Fatal("prefetch not started")
	}
	if c.Prefetch(bb) {
		t.Fatal("a second prefetch started while one is in flight")
	}
	for i := 0; i < 5 && !c.Resident(a); i++ {
		c.PollPrefetch()
	}
	if !c.Resident(a) || c.PrefetchBusy() {
		t.Fatal("sound not uploaded after the read")
	}
	if c.Prefetch(a) {
		t.Fatal("prefetch of a resident sound")
	}
	if c.Prefetch(big) {
		t.Fatal("prefetch of a sound over PrefetchMax")
	}
	// A sync Play of another sound while a prefetch is in flight.
	if !c.Prefetch(bb) {
		t.Fatal("second prefetch")
	}
	if !c.Play(big, 1, 0).Valid() {
		t.Fatal("play of a big sound during a prefetch")
	}
	for i := 0; i < 5 && !c.Resident(bb); i++ {
		c.PollPrefetch()
	}
	if !c.Resident(bb) {
		t.Fatal("prefetched sound lost")
	}
	if !c.Play(bb, 1, 0).Valid() {
		t.Fatal("prefetched sound does not play")
	}
}

// A NewCacheN cache allocates nothing after it is made: registration up to
// its size, prefetch, uploads, evictions and plays (review C3).
func TestFixedCacheNoAlloc(t *testing.T) {
	setup(t, 0)
	var sounds []snd.Sound
	for i := 0; i < 40; i++ {
		sounds = append(sounds, snd.Sound{Name: "s" + string(rune('A'+i)) + ".wav", Rate: 22050, PCM: make([]int16, 28*(20+i))})
	}
	path := t.TempDir() + "/t.snd"
	if err := os.WriteFile(path, snd.BuildBank(sounds), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := OpenBank("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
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
		if !c.Resident(id) && c.Prefetch(id) {
			for spin := 0; c.PrefetchBusy(); spin++ {
				if spin > 1000 {
					t.Fatal("prefetch never finished")
				}
				c.PollPrefetch()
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
}

// A NewBankCache cache gives its few slots to the bank's sounds on first
// use and allocates nothing after it is made.
func TestBankCacheSlots(t *testing.T) {
	setup(t, 0)
	var sounds []snd.Sound
	for i := 0; i < 40; i++ {
		sounds = append(sounds, snd.Sound{Name: "s" + string(rune('a'+i)) + ".wav", Rate: 22050, PCM: make([]int16, 28*(20+i))})
	}
	path := t.TempDir() + "/t.snd"
	if err := os.WriteFile(path, snd.BuildBank(sounds), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := OpenBank("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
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
	// Six sounds play at once: all slots are pinned.
	for i := 0; i < 6; i++ {
		if !c.Play(SoundID(i), 1, 0).Valid() {
			t.Fatalf("play %d", i)
		}
	}
	if c.Play(6, 1, 0).Valid() || c.Resident(6) {
		t.Fatal("a seventh sound took the slot of a playing one")
	}
	fake.now += 10000000
	if !c.Play(6, 1, 0).Valid() || !c.Resident(6) || c.Slots() != 6 {
		t.Fatal("slot not given again after the sounds ended")
	}
	if c.Resident(0) {
		t.Fatal("the least recently used sound kept its slot")
	}
	if !c.Prefetch(20) {
		t.Fatal("prefetch")
	}
	for i := 0; i < 5 && !c.Resident(20); i++ {
		c.PollPrefetch()
	}
	if !c.Resident(20) {
		t.Fatal("prefetched sound not resident")
	}
	k := 0
	n := testing.AllocsPerRun(50, func() {
		id := SoundID(k % 40)
		k++
		if !c.Resident(id) && c.Prefetch(id) {
			for spin := 0; c.PrefetchBusy(); spin++ {
				if spin > 1000 {
					t.Fatal("prefetch never finished")
				}
				c.PollPrefetch()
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
}

// PreloadMany reads the sounds in as few reads as the buffer and the gaps
// allow and uploads them in bank order.
func TestPreloadMany(t *testing.T) {
	setup(t, 0)
	var sounds []snd.Sound
	for i := 0; i < 30; i++ {
		sounds = append(sounds, snd.Sound{Name: "s" + string(rune('a'+i)) + ".wav", Rate: 22050, PCM: make([]int16, 28*(20+i))})
	}
	path := t.TempDir() + "/t.snd"
	if err := os.WriteFile(path, snd.BuildBank(sounds), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := OpenBank("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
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
	// A buffer smaller than the run splits it; one smaller than a sound
	// falls back to a plain Preload.
	c2 := NewBankCache(0, b, 64)
	reads, err = c2.PreloadMany([]SoundID{0, 1, 2, 3}, make([]byte, 1000))
	if err != nil || reads < 2 || !c2.Resident(0) || !c2.Resident(3) {
		t.Fatalf("split: reads %d err %v", reads, err)
	}
	c3 := NewBankCache(0, b, 64)
	if reads, err = c3.PreloadMany([]SoundID{29}, make([]byte, 100)); err != nil || reads != 1 || !c3.Resident(29) {
		t.Fatalf("small buffer: reads %d err %v", reads, err)
	}
}
