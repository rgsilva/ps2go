package snd

import (
	"math"
	"testing"
)

func snr(a, b []int16) float64 {
	var s, e float64
	for i := range a {
		s += float64(a[i]) * float64(a[i])
		d := float64(a[i]) - float64(b[i])
		e += d * d
	}
	return 10 * math.Log10(s/e)
}

func TestRoundTrip(t *testing.T) {
	pcm := Tone(440, 22050, 22050, 12000)
	t2 := Tone(1330, 22050, 22050, 3000)
	for i := range pcm {
		pcm[i] += t2[i]
	}
	blocks := EncodeMono(pcm, false)
	got := DecodeMono(blocks)
	if len(got) < len(pcm) {
		t.Fatalf("decoded %d samples, want >= %d", len(got), len(pcm))
	}
	if s := snr(pcm, got[:len(pcm)]); s < 30 {
		t.Fatalf("SNR %.1f dB, want >= 30", s)
	}
}

func TestBank(t *testing.T) {
	a := Sound{Name: Key("effect\\b.wav"), Rate: 22050, PCM: Tone(300, 22050, 1000, 8000)}
	b := Sound{Name: Key("DATA\\wav\\a"), Rate: 11025, PCM: Tone(500, 11025, 5000, 8000), Looped: true}
	raw := BuildBank([]Sound{a, b})
	n, err := IndexSize(raw[:BankHeader])
	if err != nil {
		t.Fatal(err)
	}
	ix, err := ParseIndex(raw[:n])
	if err != nil || ix.Len() != 2 {
		t.Fatal(err, ix)
	}
	if ix.Name(0) != "a.wav" || ix.Name(1) != "effect/b.wav" {
		t.Fatalf("names %q %q", ix.Name(0), ix.Name(1))
	}
	for _, s := range []Sound{a, b} {
		i := ix.Find(s.Name)
		if i < 0 {
			t.Fatalf("%s not found", s.Name)
		}
		e := ix.Entry(i)
		if e.Off%16 != 0 || (e.Size-BlobHeader)%BlobPadBytes != 0 || int(e.Frames) != len(s.PCM) || e.Loop != s.Looped {
			t.Fatalf("entry %+v", e)
		}
		blob := raw[e.Off : e.Off+e.Size]
		if string(blob[:4]) != "APCM" {
			t.Fatal("no APCM header")
		}
	}
	if ix.Find("zzz.wav") != -1 || ix.Find("a") != -1 {
		t.Fatal("found a missing name")
	}
}

func TestMusicLoop(t *testing.T) {
	// A tone whose period divides the loop length: seamless at the seam.
	rate := 22050
	n := 28 * 441 // 441 groups = 0.56 s; 50 Hz tone has 441 samples per period
	pcm := Tone(50, rate, n, 10000)
	m := EncodeMusic(pcm, 1, rate, 0)
	info, err := ParseMusic(m)
	if err != nil || info.Groups != 441 || info.Frames != n || info.DataOff != MusicData {
		t.Fatal(err, info)
	}
	// Decode two passes the way the player does.
	var d Decoder
	var out []int16
	var tmp [BlockSamples]int16
	for pass := 0; pass < 2; pass++ {
		d = Decoder{}
		for g := 0; g < info.Groups; g++ {
			d.Block(m[info.DataOff+g*BlockBytes:], tmp[:])
			out = append(out, tmp[:]...)
		}
	}
	for i := range pcm {
		if out[i] != out[n+i] {
			t.Fatalf("second pass differs at %d", i)
		}
	}
	if s := snr(pcm, out[:n]); s < 30 {
		t.Fatalf("SNR %.1f", s)
	}
	// The step across the seam is as small as inside the signal.
	step := math.Abs(float64(out[n]) - float64(out[n-1]))
	if step > 1500 {
		t.Fatalf("seam step %.0f", step)
	}
}
