// mkaudiotest writes the sound files examples/audiotest plays: an effect
// archive of tones and two looping music streams (one mono, one stereo),
// all with a whole number of periods in the loop.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/rgsilva/ps2go/audio/snd"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: mkaudiotest outdir")
		os.Exit(2)
	}
	dir := os.Args[1]
	must(os.MkdirAll(dir, 0o755))
	const rate = 22050
	var sounds []snd.Sound
	for _, t := range []struct {
		name string
		freq float64
		ms   int
	}{{"tone_a.wav", 1000, 400}, {"tone_b.wav", 1500, 400}, {"tone_c.wav", 2000, 400}, {"beep.wav", 3000, 150}} {
		n := rate * t.ms / 1000
		sounds = append(sounds, snd.Sound{Name: snd.Key(t.name), Rate: rate, PCM: snd.Tone(t.freq, rate, n, 16000)})
	}
	write(dir, "sfx.snd", snd.BuildBank(sounds))
	// Mono 220.5 Hz: 100 samples a period; 22400 frames = 224 periods.
	write(dir, "mus_a.mus", snd.EncodeMusic(snd.Tone(220.5, rate, 22400, 12000), 1, rate, 0))
	// Stereo 367.5 Hz left, 735 Hz right: 60 and 30 samples a period; 22680 frames.
	n := 22680
	l, r := snd.Tone(367.5, rate, n, 12000), snd.Tone(735, rate, n, 12000)
	pcm := make([]int16, 2*n)
	for i := 0; i < n; i++ {
		pcm[2*i], pcm[2*i+1] = l[i], r[i]
	}
	write(dir, "mus_b.mus", snd.EncodeMusic(pcm, 2, rate, 0))
}

func write(dir, name string, b []byte) {
	must(os.WriteFile(filepath.Join(dir, name), b, 0o644))
	fmt.Println(name, len(b), "bytes")
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
