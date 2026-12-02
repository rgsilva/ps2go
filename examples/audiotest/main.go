// audiotest exercises package audio on the console: tones on effect voices
// with pan and volume, many voices at once, a looping music stream from host:
// (and from cdrom0: when run from a disc image), a crossfade, and a frame
// loop with a 250 ms stall to show the stream keeps going. The files come
// from tools/mkaudiotest (make audiotest-data). Every phase prints a marker;
// check-audio records the SPU2 output and analyses it.
package main

import (
	"time"

	"github.com/rgsilva/ps2go/audio"
	"github.com/rgsilva/ps2go/debug"
	"github.com/rgsilva/ps2go/fio"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/libpad"
	"github.com/rgsilva/ps2go/memcard"
	"github.com/rgsilva/ps2go/sifrpc"
	"github.com/rgsilva/ps2go/ticks"
)

var failed int

func check(ok bool, what string) {
	if !ok {
		failed++
		debug.Printf("AUDIOTEST FAIL %s\n", what)
	}
}

var pad *libpad.Pad

// Modules the way cmd/ro loads them (ROM SIO2 and pad drivers, then the
// memory card), before audio.
func otherModules() {
	for _, m := range []string{"rom0:XSIO2MAN", "rom0:XPADMAN"} {
		if _, err := sifrpc.LoadModule(m); err != nil {
			debug.Printf("AUDIOTEST FAIL %v\n", err)
			failed++
			return
		}
	}
	check(libpad.Init() == nil, "pad init")
	var err error
	pad, err = libpad.Open(libpad.PORT_0, libpad.SLOT_0)
	check(err == nil, "pad open")
	check(memcard.Init() == nil, "memcard init")
	if memcard.Probe(0) == memcard.ErrUnformatted {
		check(memcard.Format(0) == nil, "format")
	}
	check(memcard.Probe(0) == nil, "memcard probe")
	memcard.Mkdir(0, "/AUDIOTEST")
}

var cardRuns, frameNo int
var cardOff bool

// coexist does what a game does beside the music: the pad, the card, the disc.
func coexist() {
	frameNo++
	i := frameNo
	if pad != nil {
		pad.Read()
	}
	if i%90 != 0 || cardOff {
		return
	}
	data := []byte("audiotest card data " + string(rune('a'+i/90%26)))
	if err := memcard.WriteFile(0, "/AUDIOTEST/t.txt", data); err != nil {
		check(false, "card write")
		return
	}
	got, err := memcard.ReadFile(0, "/AUDIOTEST/t.txt", 64)
	check(err == nil && string(got) == string(data), "card read back")
	cardRuns++
}

// frames runs n frames of about 16.7 ms and returns the longest in us.
func frames(n int) (maxUS uint64) {
	for i := 0; i < n; i++ {
		t0 := ticks.Now()
		coexist()
		audio.Update()
		work := ticks.Micros(uint64(ticks.Now() - t0))
		if work > maxUS {
			maxUS = work
		}
		time.Sleep(16 * time.Millisecond)
	}
	return
}

func main() {
	debug.Init()
	debug.Printf("AUDIOTEST start\n")
	if err := sifrpc.ResetAndPatchIOP(); err != nil {
		debug.Printf("AUDIOTEST FAIL reset: %v\n", err)
		return
	}
	otherModules()
	prefix := "host:"
	if _, err := fio.Open("cdrom0:SFX.SND"); err == nil {
		prefix = "cdrom0:"
	}
	debug.Printf("AUDIOTEST source %s\n", prefix)
	if err := audio.Init(audio.Config{}); err != nil {
		debug.Printf("AUDIOTEST FAIL init: %v\n", err)
		return
	}
	debug.Printf("AUDIOTEST init ok spu=%d voices=%d\n", audio.SPUCapacity, audio.Voices)
	bank, err := audio.OpenBank(prefix + "sfx.snd")
	if err != nil {
		debug.Printf("AUDIOTEST FAIL bank: %v\n", err)
		return
	}
	cache := audio.NewCache(0)
	a, b, c, beep := cache.Register(bank, "tone_a.wav"), cache.Register(bank, "tone_b"), cache.Register(bank, "tone_c.wav"), cache.Register(bank, "beep.wav")
	check(a >= 0 && b >= 0 && c >= 0 && beep >= 0, "register")
	for _, id := range []audio.SoundID{a, b, c, beep} {
		check(cache.Preload(id) == nil, "preload")
	}
	frames(30)

	debug.Printf("AUDIOTEST phase pan\n")
	check(cache.Play(a, 1, -1).Valid(), "play left")
	frames(35)
	check(cache.Play(b, 1, 1).Valid(), "play right")
	frames(35)
	check(cache.Play(c, 0.5, 0).Valid(), "play center half volume")
	frames(35)

	debug.Printf("AUDIOTEST phase voices\n")
	n := 0
	for i := 0; i < audio.Voices+4; i++ {
		if cache.Play(beep, 0.3, float32(i%5)/2-1).Valid() {
			n++
		}
	}
	debug.Printf("AUDIOTEST voices started=%d of %d\n", n, audio.Voices+4)
	check(n == audio.Voices, "voice count")
	frames(30)

	debug.Printf("AUDIOTEST phase music-a\n")
	check(audio.PlayMusic(prefix+"mus_a.mus", 200) == nil, "play music a")
	var worst uint64
	for i := 0; i < 5; i++ {
		if w := frames(60); w > worst {
			worst = w
		}
	}
	debug.Printf("AUDIOTEST phase crossfade\n")
	check(audio.CrossfadeMusic(prefix+"mus_b.mus", 1500) == nil, "crossfade")
	frames(240)

	debug.Printf("AUDIOTEST phase stall\n")
	frames(30)
	s0 := audio.GetStats()
	t0 := time.Now()
	for time.Since(t0) < 250*time.Millisecond { // a blocked frame (a map load)
	}
	frames(30)
	s1 := audio.GetStats()
	debug.Printf("AUDIOTEST stall underrun_frames=%d\n", s1.UnderrunFrames-s0.UnderrunFrames)

	debug.Printf("AUDIOTEST phase stop\n")
	audio.StopMusic(500)
	frames(60)
	s := audio.GetStats()
	// An IOP reset in the middle of music: audio boots again by itself, the
	// music restarts from its file and a sample is uploaded again on play.
	debug.Printf("AUDIOTEST phase reset\n")
	check(audio.PlayMusic(prefix+"mus_a.mus", 0) == nil, "play music a again")
	frames(60)
	pad = nil
	cardOff = true // the reset takes the pad and card modules
	if err := sifrpc.ResetAndPatchIOP(); err != nil {
		check(false, "second IOP reset")
	}
	frames(20)
	check(!cache.Play(a, 1, 0).Valid(), "a sample is not in SPU RAM after the reset")
	for i := 0; i < 30 && !cache.Resident(a); i++ {
		cache.PollPrefetch()
		frames(1)
	}
	st1 := audio.GetStats()
	debug.Printf("AUDIOTEST reload late=%d skipped=%d loads=%d step_max_us=%d\n", st1.Late, st1.Skipped, st1.Loads, st1.LoadStepMaxUS)
	check(cache.Resident(a) && st1.Late == 1, "upload in steps and late play after the reset")
	frames(90)
	st2 := audio.GetStats()
	check(st2.FeederAlive && st2.MusicPlaying, "music alive after the reset")
	audio.StopMusic(200)
	frames(40)
	debug.Printf("AUDIOTEST reset ok\n")
	debug.Printf("AUDIOTEST coexist card_rounds=%d\n", cardRuns)
	debug.Printf("AUDIOTEST stats ring=%d underruns=%d stalls=%d upd_avg_us=%d upd_max_us=%d feeder=%v prio main=%d feeder=%d spu_used=%d dropped=%d\n",
		s.MusicRing, s.UnderrunFrames, s.SourceStalls, s.UpdateAvgUS, s.UpdateMaxUS, s.FeederAlive, s.MainPrio, s.FeederPrio, s.SPUUsed, s.Dropped)
	check(s.FeederAlive, "feeder alive")
	check(!audio.MusicPlaying(), "music stopped")
	if failed == 0 {
		debug.Printf("AUDIOTEST PASS\n")
	}
	for {
		time.Sleep(time.Second)
	}
}
