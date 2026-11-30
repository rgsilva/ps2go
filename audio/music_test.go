package audio

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rgsilva/ps2go/audio/snd"
	"github.com/rgsilva/ps2go/fio"
)

// pump runs Update with the output consuming everything the ring holds and
// returns what it carried.
func pump(t *testing.T, frames int) []int16 {
	t.Helper()
	var out []int16
	mask := uint32(1)<<uint(ringLog2) - 1
	idle := 0
	for len(out) < frames*2 {
		fake.now += 16000
		before := fake.wr
		Update()
		if d := fake.wr - before; d > mask+1 {
			t.Fatalf("ring moved %d frames in one update (wrapped?)", d)
		}
		for p := before; p != fake.wr; p++ {
			k := (p & mask) * 2
			out = append(out, fake.ring[k], fake.ring[k+1])
		}
		fake.rd = fake.wr
		if fake.wr != before {
			idle = 0
		} else if idle++; idle > 6000 {
			t.Fatal("music produced nothing")
		}
	}
	return out[:frames*2]
}

func writeTone(t *testing.T, dir, name string, f0 float64, ch, frames int) []int16 {
	pcm := make([]int16, frames*ch)
	tone := snd.Tone(f0, 22050, frames, 9000)
	for i := 0; i < frames; i++ {
		for c := 0; c < ch; c++ {
			pcm[i*ch+c] = tone[i] / int16(c+1)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, name), snd.EncodeMusic(pcm, ch, 22050, 0), 0o644); err != nil {
		t.Fatal(err)
	}
	return pcm
}

// decodeLoop returns n frames (stereo) of the file's stream, looping.
func decodeLoop(path string, n int) []int16 {
	b, _ := os.ReadFile(path)
	info, _ := snd.ParseMusic(b)
	var out []int16
	var d [2]snd.Decoder
	var l, r [28]int16
	for len(out) < n*2 {
		d = [2]snd.Decoder{}
		for g := 0; g < info.Groups && len(out) < n*2; g++ {
			o := info.DataOff + g*info.GroupBytes()
			d[0].Block(b[o:], l[:])
			if info.Channels == 2 {
				d[1].Block(b[o+16:], r[:])
			} else {
				r = l
			}
			for i := 0; i < 28; i++ {
				out = append(out, l[i], r[i])
			}
		}
	}
	return out[:n*2]
}

func TestMusicLoopsSeamlessly(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, dir, "a.mus", 441, 1, 28*100) // 2800 frames: loops many times in 40000
	writeTone(t, dir, "b.mus", 735, 2, 28*300)
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	if err := PlayMusic("host:"+filepath.Join(dir, "a.mus"), 0); err != nil {
		t.Fatal(err)
	}
	got := pump(t, 40000)
	want := decodeLoop(filepath.Join(dir, "a.mus"), 40000)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d (frame %d, loop %d): got %d want %d", i, i/2, i/2/2800, got[i], want[i])
		}
	}
	// Crossfade to B: afterwards the stream is B's own.
	if err := CrossfadeMusic("host:"+filepath.Join(dir, "b.mus"), 500); err != nil {
		t.Fatal(err)
	}
	pump(t, 22050)
	tail := pump(t, 9000)
	wantB := decodeLoop(filepath.Join(dir, "b.mus"), 400000)
	// Find where the tail sits in B's stream (its phase is not known).
	found := false
	for off := 0; off < 8400*2 && !found; off += 2 {
		ok := true
		for i := 0; i < 400 && ok; i++ {
			ok = tail[i] == wantB[(off+i)%len(wantB)]
		}
		found = ok
	}
	if !found {
		t.Fatal("after the crossfade the output is not B")
	}
	StopMusic(100)
	for i := 0; i < 60; i++ {
		fake.now += 16000
		fake.rd = fake.wr
		Update()
	}
	if MusicPlaying() {
		t.Fatal("music still on after the fade out")
	}
}

func TestMusicRejectsOtherRate(t *testing.T) {
	dir := t.TempDir()
	pcm := make([]int16, 28*10)
	os.WriteFile(filepath.Join(dir, "x.mus"), snd.EncodeMusic(pcm, 1, 11025, 0), 0o644)
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	if err := PlayMusic("host:"+filepath.Join(dir, "x.mus"), 0); err != ErrRate {
		t.Fatalf("got %v", err)
	}
}

// Reads slower than a buffer lasts, during a crossfade: both streams must
// keep going (no stream may wait for the other's read to be scheduled).
func TestMusicSlowReadsCrossfade(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, dir, "a.mus", 441, 2, 28*3000)
	writeTone(t, dir, "b.mus", 735, 2, 28*3000)
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	defer func(d int) { fio.HostReadDelay = d }(fio.HostReadDelay)
	fio.HostReadDelay = 40
	if err := PlayMusic("host:"+filepath.Join(dir, "a.mus"), 0); err != nil {
		t.Fatal(err)
	}
	pump(t, 30000)
	if err := CrossfadeMusic("host:"+filepath.Join(dir, "b.mus"), 2000); err != nil {
		t.Fatal(err)
	}
	pump(t, 200000)
	if !MusicPlaying() {
		t.Fatal("music stopped")
	}
	StopMusic(0)
}

// A failed read is retried at its offset; reads that keep failing stop the
// music with a count instead of stalling it.
func TestMusicReadFailures(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, dir, "a.mus", 441, 2, 28*3000)
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	if err := PlayMusic("host:"+filepath.Join(dir, "a.mus"), 0); err != nil {
		t.Fatal(err)
	}
	e0 := readErrs
	fio.HostReadFail = 3
	got := pump(t, 84000)
	want := decodeLoop(filepath.Join(dir, "a.mus"), 84000)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d differs after retried reads", i)
		}
	}
	if readErrs-e0 != 3 {
		t.Fatalf("read errors %d", readErrs-e0)
	}
	fio.HostReadFail = 1000
	for i := 0; i < 2000 && MusicPlaying(); i++ {
		fake.now += 16000
		fake.rd = fake.wr
		Update()
	}
	fio.HostReadFail = 0
	if MusicPlaying() {
		t.Fatal("music still on with every read failing")
	}
}

// StopMusic(0) leaves the ring empty (one flush call).
func TestMusicStopFlushes(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, dir, "a.mus", 441, 2, 28*300)
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	if err := PlayMusic("host:"+filepath.Join(dir, "a.mus"), 0); err != nil {
		t.Fatal(err)
	}
	fake.now += 16000
	Update()
	if fake.wr == fake.rd {
		t.Fatal("nothing queued")
	}
	StopMusic(0)
	if fake.wr != fake.rd || ringWr != fake.rd {
		t.Fatalf("ring not flushed: wr %d rd %d", fake.wr, fake.rd)
	}
}

// Another loader holds the file service long enough for both music buffers
// to run dry; once it is free, the music must read again by itself.
func TestMusicResumesAfterBusyService(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, dir, "a.mus", 441, 2, 28*3000)
	other := filepath.Join(dir, "other.bin")
	if err := os.WriteFile(other, make([]byte, 65536), 0o644); err != nil {
		t.Fatal(err)
	}
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	if err := PlayMusic("host:"+filepath.Join(dir, "a.mus"), 0); err != nil {
		t.Fatal(err)
	}
	pump(t, 2000)
	f, err := fio.Open("host:" + other)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	defer func(d int) { fio.HostReadDelay = d }(fio.HostReadDelay)
	fio.HostReadDelay = 1 << 30
	if err := f.StartRead(make([]byte, 4096), 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		fake.now += 16000
		fake.rd = fake.wr
		Update()
	}
	fio.HostReadDelay = 1
	if done, err := f.ReadDone(); !done || err != nil {
		t.Fatalf("other read: %v %v", done, err)
	}
	w := fake.wr
	for i := 0; i < 120; i++ {
		fake.now += 16000
		fake.rd = fake.wr
		Update()
	}
	if fake.wr == w {
		t.Fatal("music stalled after the file service was busy")
	}
	StopMusic(0)
}

// A stream inside a larger file (an archive member) plays like the loose
// file: same samples, the loop stays inside the member.
func TestMusicAtOffset(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, dir, "a.mus", 441, 2, 28*100)
	a, _ := os.ReadFile(filepath.Join(dir, "a.mus"))
	const base = 6 * 2048
	junk := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = 0x77
		}
		return b
	}
	arc := append(append(junk(base), a...), junk(5000)...)
	os.WriteFile(filepath.Join(dir, "arc.dat"), arc, 0o644)
	inited, bootGen = false, -1
	if err := Init(Config{}); err != nil {
		t.Fatal(err)
	}
	if err := PlayMusicAt("host:"+filepath.Join(dir, "arc.dat"), base, 0); err != nil {
		t.Fatal(err)
	}
	got := pump(t, 30000)
	want := decodeLoop(filepath.Join(dir, "a.mus"), 30000)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d: got %d want %d", i, got[i], want[i])
		}
	}
	if err := CrossfadeMusicAt("host:"+filepath.Join(dir, "arc.dat"), base, 100); err != nil {
		t.Fatal(err)
	}
	pump(t, 22050)
}
