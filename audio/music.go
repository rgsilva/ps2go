package audio

import (
	"io"
	"math"

	"github.com/rgsilva/ps2go/audio/snd"
	"github.com/rgsilva/ps2go/fio"
)

const (
	chunkBytes = 16384
	maxGroups  = 48 // groups (28 frames) decoded per Update at most
	fadeSteps  = 1024
	bvolMax    = 0x3fff
)

// stream is one music file being decoded.
type stream struct {
	f       *fio.File
	path    string
	base    int64 // where the stream starts inside the file
	info    snd.MusicInfo
	buf     [2][]byte
	have    [2]int // valid bytes in buf[i]
	pos     int    // read position in buf[cur]
	cur     int
	reading int // buffer a started read fills, -1 none
	readLen int
	readOff int64 // where the started read began
	fails   int   // failed reads in a row
	fileOff int64 // where the next chunk starts
	grpDone int   // groups decoded, counted from the stream start
	grp     int   // next group within the file
	dec     [2]snd.Decoder
	open    bool
	ready   bool  // buf[cur] holds data
	gain    int32 // Q15 at the start of the next group
	// Fade: frames done of total, and the kind.
	fadePos, fadeTotal int
}

var (
	cur, nxt     stream
	ringBuf      []int16
	ringLog2     int
	ringWr       uint32
	targetFrames int
	cross        bool // cur fades out while nxt fades in
	fadeIn       bool // cur fades in
	fadeOut      bool // cur fades out, then stops
	musicOn      bool
	stalls       int
	readErrs     int
	sinTab       [fadeSteps + 1]int32
	bvolNow      int
	bvolMute     int64 // hardware stream volume stays 0 until this time
	startSil     bool
)

func init() {
	for i := range sinTab {
		sinTab[i] = int32(math.Sin(float64(i)/fadeSteps*math.Pi/2)*32767 + 0.5)
	}
}

func musicBoot() error {
	n := cfg.Rate * cfg.BufferMS / 1000 * 2
	lg := 10
	for 1<<uint(lg) < n {
		lg++
	}
	if ringBuf == nil || ringLog2 != lg {
		ringLog2 = lg
		ringBuf = make([]int16, 2<<uint(lg))
	}
	targetFrames = cfg.Rate * cfg.BufferMS / 1000
	ringWr = 0
	if cur.buf[0] == nil {
		for _, s := range []*stream{&cur, &nxt} {
			s.buf[0], s.buf[1] = alignedBuf(chunkBytes), alignedBuf(chunkBytes)
		}
	}
	if cfg.NoFeeder {
		sysFeedStop()
	} else if r := sysFeedStart(ringBuf, lg, cfg.FeederPriority); r != 0 {
		return ErrBoot
	}
	// A stream left from before an IOP reset is opened again and restarts
	// at the beginning of its file.
	for _, s := range []*stream{&cur, &nxt} {
		if s.open {
			s.reopen()
		}
	}
	bvolNow = -1
	return nil
}

func musicClose() {
	cur.close()
	nxt.close()
	musicOn, cross, fadeIn, fadeOut = false, false, false, false
	sysFeedOn(false)
}

func (s *stream) close() {
	if s.open {
		if s.reading >= 0 {
			s.f.ReadDone()
			for {
				if d, _ := s.f.ReadDone(); d {
					break
				}
			}
		}
		s.f.Close()
	}
	s.open = false
	s.f = nil
}

// reopen opens the file again after an IOP reset.
func (s *stream) reopen() {
	s.f.Close()
	f, err := fio.Open(s.path)
	if err != nil {
		s.open, s.f = false, nil
		if s == &cur {
			musicOn = false
			sysFeedOn(false)
		}
		return
	}
	s.f = f
	s.rewind()
	if s.fillSync(0) != nil {
		s.close()
		return
	}
	s.ready = true
	s.fill()
}

// rewind restarts at the loop start (or the start) with fresh reads.
func (s *stream) rewind() {
	s.reading, s.ready, s.have, s.fails = -1, false, [2]int{}, 0
	s.pos, s.cur = 0, 0
	s.dec = [2]snd.Decoder{}
	s.grp = 0
	s.grpDone = 0
	s.fileOff = s.base + int64(s.info.DataOff)
}

func (s *stream) openFile(path string, base int64) error {
	f, err := fio.Open(path)
	if err != nil {
		return err
	}
	var h [snd.MusicHeader]byte
	if _, err := f.ReadAt(h[:], base); err != nil && err != io.EOF {
		f.Close()
		return err
	}
	info, err := snd.ParseMusic(h[:])
	if err != nil {
		f.Close()
		return ErrFormat
	}
	if info.Rate != cfg.Rate {
		f.Close()
		return ErrRate
	}
	s.f, s.path, s.base, s.info, s.open = f, path, base, info, true
	s.rewind()
	// First chunk synchronously so the stream starts at once.
	if err := s.fillSync(0); err != nil {
		s.close()
		return err
	}
	s.ready = true
	s.fill()
	return nil
}

// chunkLen is how many bytes the chunk at fileOff holds: to the end of the
// groups.
func (s *stream) nextChunk() (off int64, n int) {
	gb := s.info.GroupBytes()
	end := s.base + int64(s.info.DataOff) + int64(s.info.Groups*gb)
	if s.fileOff >= end {
		s.fileOff = s.base + int64(s.info.DataOff) + int64(s.info.LoopStart/snd.BlockSamples*gb)
	}
	n = chunkBytes
	if rest := end - s.fileOff; int64(n) > rest {
		n = int(rest)
	}
	return s.fileOff, n
}

func (s *stream) fillSync(b int) error {
	off, n := s.nextChunk()
	if _, err := s.f.ReadAt(s.buf[b][:n], off); err != nil && err != io.EOF {
		return err
	}
	s.have[b] = n
	s.fileOff = off + int64(n)
	return nil
}

func (s *stream) startRead(b int) {
	off, n := s.nextChunk()
	if s.f.StartRead(s.buf[b][:n], off) != nil {
		return
	}
	s.reading, s.readLen, s.readOff = b, n, off
	s.fileOff = off + int64(n)
}

// maxReadFails is how many failed reads in a row stop a stream.
const maxReadFails = 8

// poll finishes a started read when it is done; a failed chunk is read
// again.
func (s *stream) poll() {
	if s.reading < 0 {
		return
	}
	done, err := s.f.ReadDone()
	if !done {
		return
	}
	if err == nil {
		s.have[s.reading] = s.readLen
		s.fails = 0
	} else {
		s.fileOff = s.readOff
		s.fails++
		readErrs++
	}
	s.reading = -1
}

// wantsRead reports whether the buffer not being played is empty and no
// read fills it.
func (s *stream) wantsRead() bool {
	return s.open && s.reading < 0 && s.have[1-s.cur] == 0 && s.fails < maxReadFails
}

// fill starts the read of the empty buffer when the file service is free:
// it never waits for another file's read.
func (s *stream) fill() {
	if s.wantsRead() && !fio.Busy() {
		s.startRead(1 - s.cur)
	}
}

// MusicReadWanted reports whether music waits for the file service to fill
// a buffer. A program that starts its own reads (fio.StartRead) leaves the
// service free while this is true, so Update can start the music's read.
func MusicReadWanted() bool {
	return musicOn && sysFeedAlive() && (cur.wantsRead() || nxt.wantsRead())
}

// next returns the 16*channels bytes of the next group, or nil when the
// data is not there yet.
func (s *stream) group() []byte {
	gb := s.info.GroupBytes()
	if s.pos+gb > s.have[s.cur] {
		o := 1 - s.cur
		if s.reading == o || s.have[o] == 0 {
			return nil
		}
		s.have[s.cur] = 0
		s.cur, s.pos = o, 0
		if s.pos+gb > s.have[s.cur] {
			return nil
		}
	}
	return s.buf[s.cur][s.pos : s.pos+gb]
}

// consume advances past the group group() returned.
func (s *stream) consume() {
	s.pos += s.info.GroupBytes()
	s.grp++
	if s.grp >= s.info.Groups {
		s.grp = s.info.LoopStart / snd.BlockSamples
		s.dec = [2]snd.Decoder{}
	}
	s.fill()
}

func (s *stream) decode(l, r *[snd.BlockSamples]int16) {
	b := s.group()
	s.dec[0].Block(b, l[:])
	if s.info.Channels == 2 {
		s.dec[1].Block(b[snd.BlockBytes:], r[:])
	} else {
		*r = *l
	}
	s.consume()
}

// Music API.

// PlayMusic stops what plays and starts the music file at path (looping),
// fading in over fadeMS (0 = at once). The file must be at the output
// rate. Errors leave the old music playing.
func PlayMusic(path string, fadeMS int) error { return PlayMusicAt(path, 0, fadeMS) }

// PlayMusicAt is PlayMusic for a music stream that starts at byte base of
// the file (a member of an archive); its header offsets are relative to base.
func PlayMusicAt(path string, base int64, fadeMS int) error {
	if !ensure() {
		return ErrNotInit
	}
	if err := nxt.openFile(path, base); err != nil {
		return err
	}
	cur.close()
	cur, nxt = nxt, cur
	cross, fadeOut = false, false
	startMusicRing()
	if fadeMS > 0 {
		fadeIn = true
		cur.fadePos, cur.fadeTotal = 0, fadeMS*cfg.Rate/1000
		cur.gain = 0
	} else {
		fadeIn = false
		cur.gain = 32768
	}
	return nil
}

func startMusicRing() {
	if !musicOn {
		musicOn = true
		sysFeedOn(true)
	}
}

// CrossfadeMusic fades the playing music out and the file at path in over
// ms. Without music playing it is PlayMusic.
func CrossfadeMusic(path string, ms int) error { return CrossfadeMusicAt(path, 0, ms) }

// CrossfadeMusicAt is CrossfadeMusic for a stream at byte base of the file.
func CrossfadeMusicAt(path string, base int64, ms int) error {
	if !ensure() {
		return ErrNotInit
	}
	if !musicOn || !cur.open || ms <= 0 {
		return PlayMusicAt(path, base, ms)
	}
	if cross {
		// A crossfade in progress: the incoming one takes over at once.
		cur.close()
		cur, nxt = nxt, cur
		cross = false
	}
	if err := nxt.openFile(path, base); err != nil {
		return err
	}
	nxt.gain = 0
	cross, fadeIn, fadeOut = true, false, false
	cur.fadePos, cur.fadeTotal = 0, ms*cfg.Rate/1000
	return nil
}

// StopMusic fades the music out over fadeMS and stops it; 0 stops at once
// (the output is muted for the ~110 ms audsrv still holds).
func StopMusic(fadeMS int) {
	if !musicOn {
		return
	}
	if fadeMS <= 0 {
		cur.close()
		nxt.close()
		cross, fadeIn, fadeOut, musicOn = false, false, false, false
		sysFeedOn(false)
		bvolMute = sysNowUS() + 150000
		ringWr = sysRingFlush()
		return
	}
	if cross {
		cur.close()
		cur, nxt = nxt, cur
		cross = false
	}
	fadeOut, fadeIn = true, false
	cur.fadePos, cur.fadeTotal = 0, fadeMS*cfg.Rate/1000
}

// MusicPlaying reports whether music is on (fading out counts).
func MusicPlaying() bool { return musicOn }

// fadeGain returns the Q15 gain of a fade at position p of total frames
// (equal power: in = sin, out = cos).
func fadeGain(p, total int, in bool) int32 {
	if p >= total {
		p = total
	}
	i := p * fadeSteps / total
	if in {
		return sinTab[i]
	}
	return sinTab[fadeSteps-i]
}

func musicUpdate() {
	if !musicOn {
		return
	}
	if !sysFeedAlive() {
		return
	}
	cur.poll()
	if nxt.open {
		nxt.poll()
	}
	// Reads are started here too, not only after a decoded group: a stream
	// whose buffers both ran dry decodes nothing until a read is started.
	cur.fill()
	if nxt.open {
		nxt.fill()
	}
	if cur.fails >= maxReadFails || nxt.open && nxt.fails >= maxReadFails {
		// The disc keeps failing: the music stops (Stats.MusicReadErrors).
		StopMusic(0)
		return
	}
	rd := sysRingRd()
	fill := int(ringWr - rd)
	if fill < 0 {
		// The ring was flushed behind us.
		ringWr = rd
		fill = 0
	}
	mask := uint32(1)<<uint(ringLog2) - 1
	var l, r, l2, r2 [snd.BlockSamples]int16
	for g := 0; g < maxGroups && fill < targetFrames; g++ {
		if cur.group() == nil || (cross && nxt.group() == nil) {
			stalls++
			break
		}
		cur.decode(&l, &r)
		var g1, g2 int32 = cur.gain, 0
		var e1, e2 int32 = g1, 0
		switch {
		case cross:
			nxt.decode(&l2, &r2)
			a := cur.fadePos
			b := a + snd.BlockSamples
			g1, e1 = fadeGain(a, cur.fadeTotal, false), fadeGain(b, cur.fadeTotal, false)
			g2, e2 = fadeGain(a, cur.fadeTotal, true), fadeGain(b, cur.fadeTotal, true)
		case fadeIn:
			a := cur.fadePos
			g1, e1 = fadeGain(a, cur.fadeTotal, true), fadeGain(a+snd.BlockSamples, cur.fadeTotal, true)
		case fadeOut:
			a := cur.fadePos
			g1, e1 = fadeGain(a, cur.fadeTotal, false), fadeGain(a+snd.BlockSamples, cur.fadeTotal, false)
		default:
			g1, e1 = 32768, 32768
		}
		d1 := (e1 - g1) / snd.BlockSamples
		d2 := (e2 - g2) / snd.BlockSamples
		for i := 0; i < snd.BlockSamples; i++ {
			sl := int32(l[i]) * g1 >> 15
			sr := int32(r[i]) * g1 >> 15
			if cross {
				sl += int32(l2[i]) * g2 >> 15
				sr += int32(r2[i]) * g2 >> 15
				g2 += d2
			}
			g1 += d1
			if sl > 32767 {
				sl = 32767
			} else if sl < -32768 {
				sl = -32768
			}
			if sr > 32767 {
				sr = 32767
			} else if sr < -32768 {
				sr = -32768
			}
			k := (ringWr & mask) * 2
			ringBuf[k], ringBuf[k+1] = int16(sl), int16(sr)
			ringWr++
		}
		fill += snd.BlockSamples
		if cross || fadeIn || fadeOut {
			cur.fadePos += snd.BlockSamples
			if cur.fadePos >= cur.fadeTotal {
				switch {
				case cross:
					cur.close()
					cur, nxt = nxt, cur
					cross = false
				case fadeIn:
					fadeIn = false
				case fadeOut:
					cur.close()
					musicOn, fadeOut = false, false
					sysFeedOn(false)
				}
			}
		}
		if !musicOn {
			break
		}
	}
	sysRingCommit(ringWr)
}

// applyBVOL sets the hardware stream volume (master * music).
func applyBVOL(force bool) {
	if force {
		bvolNow = -1
	}
}

func bvolWanted() int {
	if sysNowUS() < bvolMute {
		return 0
	}
	return int(master * musicVol * bvolMax)
}

// rampBVOL moves the hardware stream volume toward its target: down at
// once, up in steps of 1/16 per frame.
func rampBVOL() {
	if !inited {
		return
	}
	w := bvolWanted()
	if bvolNow < 0 {
		bvolNow = w
		sysSetVolume(w)
		return
	}
	if w == bvolNow {
		return
	}
	if w > bvolNow+bvolMax/16 {
		w = bvolNow + bvolMax/16
	}
	bvolNow = w
	sysSetVolume(w)
}

func fillMusicStats(s *Stats) {
	s.MusicPlaying = musicOn
	if inited && ringBuf != nil {
		s.MusicRing = int(ringWr - sysRingRd())
		s.UnderrunFrames = sysUnderruns()
		s.FedFrames = sysFed()
	}
	s.SourceStalls = stalls
	s.MusicReadErrors = readErrs
	s.FeederAlive = inited && sysFeedAlive()
}
