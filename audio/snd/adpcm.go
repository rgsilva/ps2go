// Package snd holds the sound formats of the audio package that the host
// asset tool and the console share: the SPU ADPCM codec ("VAG" blocks), the
// sound effect archive and the music stream file.
//
// SPU ADPCM packs 28 samples into a 16-byte block: byte 0 = filter<<4 |
// shift, byte 1 = flags, bytes 2..15 = 4-bit samples, low nibble first.
package snd

// Block geometry.
const (
	BlockBytes   = 16
	BlockSamples = 28
)

// Block flags (byte 1).
const (
	FlagEnd       = 1 // last block; with FlagRepeat the voice jumps to the loop start
	FlagRepeat    = 2
	FlagLoopStart = 4
)

// Filter coefficients, in 1/64.
var filters = [5][2]int32{{0, 0}, {60, 0}, {115, -52}, {98, -55}, {122, -60}}

// A Decoder holds the two previous output samples.
type Decoder struct{ H1, H2 int32 }

func clamp16(v int32) int32 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return v
}

// Block decodes the 16-byte block b into out[:28] and returns its flags.
func (d *Decoder) Block(b []byte, out []int16) byte {
	_ = b[15]
	_ = out[27]
	f := int(b[0] >> 4)
	if f > 4 {
		f = 0
	}
	shift := uint(b[0] & 15)
	if shift > 12 {
		shift = 9
	}
	c1, c2 := filters[f][0], filters[f][1]
	h1, h2 := d.H1, d.H2
	for i := 0; i < 14; i++ {
		v := b[2+i]
		s0 := int32(int16(uint16(v&15)<<12)) >> shift
		s1 := int32(int16(uint16(v>>4)<<12)) >> shift
		p := clamp16(s0 + ((h1*c1 + h2*c2 + 32) >> 6))
		h2, h1 = h1, p
		out[2*i] = int16(p)
		p = clamp16(s1 + ((h1*c1 + h2*c2 + 32) >> 6))
		h2, h1 = h1, p
		out[2*i+1] = int16(p)
	}
	d.H1, d.H2 = h1, h2
	return b[1]
}

// An Encoder encodes samples closed-loop: every block is chosen by decoding
// it, so errors do not accumulate.
type Encoder struct{ h1, h2 int32 }

// Reset clears the history, as the decoder does at a loop start.
func (e *Encoder) Reset() { e.h1, e.h2 = 0, 0 }

// Block encodes up to 28 samples (missing ones are zero) into b[:16] with
// the given flags, trying every filter and shift.
func (e *Encoder) Block(pcm []int16, flags byte, b []byte) {
	var in [BlockSamples]int32
	for i := 0; i < BlockSamples && i < len(pcm); i++ {
		in[i] = int32(pcm[i])
	}
	bestErr := int64(-1)
	var bestF, bestS int
	var bestN [BlockSamples]byte
	var bestH1, bestH2 int32
	for f := 0; f < 5; f++ {
		c1, c2 := filters[f][0], filters[f][1]
		for sh := uint(0); sh <= 12; sh++ {
			var nib [BlockSamples]byte
			var errSum int64
			h1, h2 := e.h1, e.h2
			for i := 0; i < BlockSamples; i++ {
				pred := (h1*c1 + h2*c2 + 32) >> 6
				n := quant(in[i]-pred, sh)
				d := clamp16((n<<12)>>sh + pred)
				nib[i] = byte(n & 15)
				diff := int64(in[i] - d)
				errSum += diff * diff
				h2, h1 = h1, d
			}
			if bestErr < 0 || errSum < bestErr {
				bestErr, bestF, bestS, bestN, bestH1, bestH2 = errSum, f, int(sh), nib, h1, h2
			}
		}
	}
	b[0] = byte(bestF<<4 | bestS)
	b[1] = flags
	for i := 0; i < 14; i++ {
		b[2+i] = bestN[2*i] | bestN[2*i+1]<<4
	}
	e.h1, e.h2 = bestH1, bestH2
}

// quant returns the nibble (-8..7) whose decoded value (n<<12)>>sh is
// nearest to r.
func quant(r int32, sh uint) int32 {
	step := int32(1) << (12 - sh)
	var g int32
	if r >= 0 {
		g = (r + step/2) / step
	} else {
		g = -((-r + step/2) / step)
	}
	if g > 7 {
		return 7
	}
	if g < -8 {
		return -8
	}
	return g
}

// EncodeMono encodes pcm as a run of blocks. Flags: the last block carries
// FlagEnd (plus FlagRepeat when loop is set, which makes a voice jump back
// to the first block, marked FlagLoopStart).
func EncodeMono(pcm []int16, loop bool) []byte {
	n := (len(pcm) + BlockSamples - 1) / BlockSamples
	if n == 0 {
		n = 1
	}
	out := make([]byte, n*BlockBytes)
	var e Encoder
	for i := 0; i < n; i++ {
		var fl byte
		if i == 0 && loop {
			fl |= FlagLoopStart
		}
		if i == n-1 {
			fl |= FlagEnd
			if loop {
				fl |= FlagRepeat
			}
		}
		lo := i * BlockSamples
		hi := lo + BlockSamples
		if hi > len(pcm) {
			hi = len(pcm)
		}
		var seg []int16
		if lo < len(pcm) {
			seg = pcm[lo:hi]
		}
		e.Block(seg, fl, out[i*BlockBytes:])
	}
	return out
}

// DecodeMono decodes blocks to samples (28 per block) until the end flag.
func DecodeMono(blocks []byte) []int16 {
	var d Decoder
	var out []int16
	var tmp [BlockSamples]int16
	for i := 0; i+BlockBytes <= len(blocks); i += BlockBytes {
		fl := d.Block(blocks[i:], tmp[:])
		out = append(out, tmp[:]...)
		if fl&FlagEnd != 0 {
			break
		}
	}
	return out
}
