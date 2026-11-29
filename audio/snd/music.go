package snd

import (
	"encoding/binary"
	"math"
)

// Music stream file ("RMUS"): SPU ADPCM blocks of 28 sample frames per
// group, one block per channel in a group, groups in time order.
//
//	0   "RMUS"
//	4   u16 version (1), u8 channels (1 or 2), u8 0
//	8   u32 rate, u32 frames, u32 loopStart (frame, multiple of 28),
//	    u32 dataOff (2048), u32 groups
//
// The decoder starts with zero history at group 0 and again at loopStart;
// at the end of the groups the stream continues at loopStart.
const (
	MusicMagic  = "RMUS"
	MusicHeader = 32
	MusicData   = 2048
)

// MusicInfo is a music file's header.
type MusicInfo struct {
	Channels  int
	Rate      int
	Frames    int // sample frames per channel
	LoopStart int // frame
	DataOff   int
	Groups    int
}

// GroupBytes is the size of one group.
func (m MusicInfo) GroupBytes() int { return m.Channels * BlockBytes }

// ParseMusic reads a header (the first MusicHeader bytes).
func ParseMusic(h []byte) (MusicInfo, error) {
	if len(h) < MusicHeader || string(h[:4]) != MusicMagic || binary.LittleEndian.Uint16(h[4:]) != 1 {
		return MusicInfo{}, ErrFormat
	}
	m := MusicInfo{Channels: int(h[6]), Rate: int(binary.LittleEndian.Uint32(h[8:])),
		Frames: int(binary.LittleEndian.Uint32(h[12:])), LoopStart: int(binary.LittleEndian.Uint32(h[16:])),
		DataOff: int(binary.LittleEndian.Uint32(h[20:])), Groups: int(binary.LittleEndian.Uint32(h[24:]))}
	if m.Channels < 1 || m.Channels > 2 || m.Rate <= 0 || m.Groups <= 0 || m.LoopStart%BlockSamples != 0 ||
		m.LoopStart/BlockSamples >= m.Groups || m.DataOff < MusicHeader {
		return MusicInfo{}, ErrFormat
	}
	return m, nil
}

// EncodeMusic encodes interleaved PCM (channels 1 or 2) at rate into a
// music file, looping back to loopStart (frames, rounded down to 28).
func EncodeMusic(pcm []int16, channels, rate, loopStart int) []byte {
	frames := len(pcm) / channels
	groups := (frames + BlockSamples - 1) / BlockSamples
	loopStart -= loopStart % BlockSamples
	out := make([]byte, MusicData, MusicData+groups*channels*BlockBytes)
	copy(out, MusicMagic)
	binary.LittleEndian.PutUint16(out[4:], 1)
	out[6] = byte(channels)
	binary.LittleEndian.PutUint32(out[8:], uint32(rate))
	binary.LittleEndian.PutUint32(out[12:], uint32(frames))
	binary.LittleEndian.PutUint32(out[16:], uint32(loopStart))
	binary.LittleEndian.PutUint32(out[20:], MusicData)
	binary.LittleEndian.PutUint32(out[24:], uint32(groups))
	enc := make([]Encoder, channels)
	var chunk [BlockSamples]int16
	var blk [BlockBytes]byte
	for g := 0; g < groups; g++ {
		if g*BlockSamples == loopStart {
			for c := range enc {
				enc[c].Reset()
			}
		}
		for c := 0; c < channels; c++ {
			for i := range chunk {
				chunk[i] = 0
				if f := g*BlockSamples + i; f < frames {
					chunk[i] = pcm[f*channels+c]
				}
			}
			var fl byte
			if g == groups-1 {
				fl = FlagEnd | FlagRepeat
			}
			enc[c].Block(chunk[:], fl, blk[:])
			out = append(out, blk[:]...)
		}
	}
	return out
}

// Tone returns n frames of a sine at freq Hz (peak amp) at rate.
func Tone(freq float64, rate, n int, amp float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(math.Sin(2*math.Pi*freq*float64(i)/float64(rate)) * amp)
	}
	return out
}
