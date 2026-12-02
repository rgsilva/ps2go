package audio

import (
	"math"
	"unsafe"

	"github.com/rgsilva/ps2go/audio/snd"
)

// SoundID names a sound registered in a Cache.
type SoundID int32

// NoSound is the zero SoundID's invalid sibling.
const NoSound SoundID = -1

// A Voice is a playing effect.
type Voice struct {
	ch     int8
	serial uint32
}

// Valid reports whether the sound was started.
func (v Voice) Valid() bool { return v.serial != 0 }

type entry struct {
	sid     SoundID // NewBankCache: the sound in this slot
	name    string
	bank    *Bank
	idx     int
	raw     []byte
	size    int // bytes in SPU RAM
	durUS   int64
	loop    bool
	res     bool
	addr    int
	lastUse uint64
	busyEnd int64
	audID   int
}

type voiceState struct {
	end    int64
	serial uint32
	ent    int32
}

// A Cache holds effect samples in SPU RAM under a byte budget. A sound is
// registered once (no upload) and uploaded when first played or preloaded;
// when room is needed the least recently used sounds that are not playing
// are dropped. audsrv frees SPU RAM only from the end of its list, so freed
// samples in the middle leave holes: when a sound does not fit for that
// reason and nothing is playing the cache uploads its sounds again, packed
// (counted as a compaction, which also cuts every voice).
//
// Use one Cache per program. Sounds that loop are not supported (audsrv has
// no key-off for a voice).
type Cache struct {
	budget                  int
	ents                    []entry
	stack                   []int32 // resident entries in upload order, as audsrv's list
	live                    int
	tick                    uint64
	serial                  uint32
	voices                  [24]voiceState
	nextAud                 int
	evict, compact, dropped int
	gen                     int
	pf                      prefetchState
	old                     []int32 // compaction scratch
	fixed                   bool    // NewCacheN: the tables never grow
	bank                    *Bank   // NewBankCache: SoundID i is the bank's sound i
	slotOf                  []int16 // NewBankCache: sound -> entry, -1 none
}

// full reports a fixed cache whose table of sounds is full.
func (c *Cache) full() bool { return c.fixed && len(c.ents) == cap(c.ents) }

var theCache *Cache

// NewCache makes a cache of at most budget bytes of SPU RAM (0 = all
// SPUCapacity). Its tables grow as sounds are registered.
func NewCache(budget int) *Cache {
	if budget <= 0 || budget > SPUCapacity {
		budget = SPUCapacity
	}
	c := &Cache{budget: budget, nextAud: 1, gen: -1, stack: make([]int32, 0, 512), old: make([]int32, 0, 512)}
	theCache = c
	return c
}

// NewCacheN is NewCache with room for at most max sounds made now: the
// cache allocates nothing afterwards (Register and AddBlob past max return
// NoSound; the Prefetch buffer is made here).
func NewCacheN(budget, max int) *Cache {
	c := NewCache(budget)
	c.fixed = true
	c.ents = make([]entry, 0, max)
	c.stack = make([]int32, 0, max)
	c.old = make([]int32, 0, max)
	c.pf.buf = alignedBuf(PrefetchMax)
	return c
}

// NewBankCache makes a cache for the sounds of bank b: SoundID i is the
// bank's sound i (no registration). The state of a sound lives in one of
// slots entries, given on first use; when all are taken, the least recently
// used one is given again (dropped from SPU RAM first if it is there and not
// playing). It allocates nothing afterwards.
func NewBankCache(budget int, b *Bank, slots int) *Cache {
	slots = min(max(slots, 1), 32767)
	c := NewCacheN(budget, slots)
	c.bank = b
	c.slotOf = make([]int16, b.Len())
	for i := range c.slotOf {
		c.slotOf[i] = -1
	}
	return c
}

// Sounds is the number of SoundIDs: registered sounds, or the bank's sounds
// for NewBankCache.
func (c *Cache) Sounds() int {
	if c.slotOf != nil {
		return len(c.slotOf)
	}
	return len(c.ents)
}

// Slots is the number of entries in use (registered sounds, or slots given).
func (c *Cache) Slots() int { return len(c.ents) }

// ref returns the entry of id, or -1 (out of range, or no slot yet).
func (c *Cache) ref(id SoundID) int {
	if id < 0 || int(id) >= c.Sounds() {
		return -1
	}
	if c.slotOf == nil {
		return int(id)
	}
	return int(c.slotOf[id])
}

// take is ref that gives a slot to a NewBankCache sound without one. It
// returns -1 when every slot holds a playing sound.
func (c *Cache) take(id SoundID) int {
	s := c.ref(id)
	if s >= 0 || c.slotOf == nil || id < 0 || int(id) >= len(c.slotOf) {
		return s
	}
	if n := len(c.ents); n < cap(c.ents) {
		c.ents = c.ents[:n+1]
		s = n
		c.ents[s].audID = c.nextAud
		c.nextAud++
	} else {
		if s = c.victim(); s < 0 {
			return -1
		}
		c.slotOf[c.ents[s].sid] = -1
	}
	be := c.bank.ix.Entry(int(id))
	e := &c.ents[s]
	e.sid, e.bank, e.idx = id, c.bank, int(id)
	e.size = int(be.Size) - snd.BlobHeader
	e.durUS = int64(be.Frames)*1000000/int64(be.Rate) + 8000
	e.loop, e.res, e.addr, e.lastUse, e.busyEnd = be.Loop, false, 0, 0, 0
	c.slotOf[id] = int16(s)
	return s
}

// victim returns the slot to give again: the least recently used one not
// in SPU RAM, else the least recently used resident one not playing (dropped).
func (c *Cache) victim() int {
	best := -1
	for i := range c.ents {
		if !c.ents[i].res && (best < 0 || c.ents[i].lastUse < c.ents[best].lastUse) {
			best = i
		}
	}
	if best >= 0 {
		return best
	}
	if best = c.lru(sysNowUS()); best >= 0 {
		c.drop(best)
		c.evict++
	}
	return best
}

func cacheReboot() {
	if theCache != nil {
		theCache.reset()
	}
}

// reset forgets what is in SPU RAM (after audsrv started again).
func (c *Cache) reset() {
	for i := range c.ents {
		c.ents[i].res = false
		c.ents[i].busyEnd = 0
	}
	c.stack = c.stack[:0]
	c.live = 0
	for i := range c.voices {
		c.voices[i] = voiceState{}
	}
}

func (c *Cache) top() int {
	if n := len(c.stack); n > 0 {
		e := &c.ents[c.stack[n-1]]
		return e.addr + e.size - spuBase
	}
	return 0
}

// Register adds the sound called name from bank (no upload). It returns
// NoSound when the bank lacks it.
func (c *Cache) Register(b *Bank, name string) SoundID {
	i := b.Find(name)
	if i < 0 {
		return NoSound
	}
	if c.slotOf != nil {
		if b != c.bank {
			return NoSound
		}
		return SoundID(i)
	}
	for j := range c.ents {
		if c.ents[j].bank == b && c.ents[j].idx == i {
			return SoundID(j)
		}
	}
	if c.full() {
		return NoSound
	}
	e := b.ix.Entry(i)
	c.ents = append(c.ents, entry{name: b.Name(i), bank: b, idx: i, size: int(e.Size) - snd.BlobHeader,
		durUS: int64(e.Frames)*1000000/int64(e.Rate) + 8000, loop: e.Loop, audID: c.nextAud})
	c.nextAud++
	return SoundID(len(c.ents) - 1)
}

// AddBlob registers a sound given as an upload blob (snd.Blob).
func (c *Cache) AddBlob(name string, blob []byte, rate, frames int) SoundID {
	if c.full() || c.slotOf != nil {
		return NoSound
	}
	raw := alignedBuf(len(blob))
	copy(raw, blob)
	c.ents = append(c.ents, entry{name: name, raw: raw, size: len(blob) - snd.BlobHeader,
		durUS: int64(frames)*1000000/int64(rate) + 8000, audID: c.nextAud})
	c.nextAud++
	return SoundID(len(c.ents) - 1)
}

// RegisterIndex adds sound i of bank (no upload, no copy of its name).
// It returns NoSound when i is out of range or the cache is full.
func (c *Cache) RegisterIndex(b *Bank, i int) SoundID {
	if i < 0 || i >= b.Len() {
		return NoSound
	}
	if c.slotOf != nil {
		if b != c.bank {
			return NoSound
		}
		return SoundID(i)
	}
	if c.full() {
		return NoSound
	}
	e := b.ix.Entry(i)
	c.ents = append(c.ents, entry{bank: b, idx: i, size: int(e.Size) - snd.BlobHeader,
		durUS: int64(e.Frames)*1000000/int64(e.Rate) + 8000, loop: e.Loop, audID: c.nextAud})
	c.nextAud++
	return SoundID(len(c.ents) - 1)
}

// Name returns the name of a registered sound.
func (c *Cache) Name(id SoundID) string {
	if c.slotOf != nil {
		return c.bank.Name(int(id))
	}
	if e := &c.ents[id]; e.name == "" && e.bank != nil {
		return e.bank.Name(e.idx)
	}
	return c.ents[id].name
}

// NameBytes returns the name of a registered sound without a copy (valid
// while its bank is open).
func (c *Cache) NameBytes(id SoundID) []byte {
	if c.slotOf != nil {
		return c.bank.NameBytes(int(id))
	}
	if e := &c.ents[id]; e.bank != nil {
		return e.bank.NameBytes(e.idx)
	}
	return []byte(c.ents[id].name)
}

// Resident reports whether the sound is in SPU RAM.
func (c *Cache) Resident(id SoundID) bool {
	s := c.ref(id)
	return s >= 0 && c.ents[s].res
}

func (c *Cache) blob(e *entry) ([]byte, error) {
	if e.raw != nil {
		return e.raw, nil
	}
	return e.bank.read(e.idx)
}

func (c *Cache) busy(e *entry, now int64) bool { return e.res && e.busyEnd > now }

func (c *Cache) lru(now int64) int {
	best := -1
	for _, si := range c.stack {
		e := &c.ents[si]
		if c.busy(e, now) {
			continue
		}
		if best < 0 || e.lastUse < c.ents[best].lastUse {
			best = int(si)
		}
	}
	return best
}

func (c *Cache) drop(i int) {
	e := &c.ents[i]
	sysFree(e.audID)
	for k, si := range c.stack {
		if int(si) == i {
			c.stack = append(c.stack[:k], c.stack[k+1:]...)
			break
		}
	}
	e.res = false
	c.live -= e.size
}

// upload sends sound i to SPU RAM: blob is its upload blob, or nil to read
// it from its bank.
func (c *Cache) upload(i int, blob []byte) error {
	e := &c.ents[i]
	b := blob
	if b == nil {
		var err error
		if b, err = c.blob(e); err != nil {
			return err
		}
	}
	if r := sysLoad(e.audID, b); r != 0 {
		return ErrNoSpace
	}
	e.addr = spuBase + c.top()
	e.res = true
	c.stack = append(c.stack, int32(i))
	c.live += e.size
	return nil
}

// ensure makes the sound resident, evicting as needed.
func (c *Cache) ensure(id SoundID) error {
	_, err := c.ensureBlob(id, nil)
	return err
}

// ensureBlob is ensure with the sound's upload blob already read (or nil).
// It returns the sound's entry.
func (c *Cache) ensureBlob(id SoundID, blob []byte) (int, error) {
	if !ensure() {
		return -1, ErrNotInit
	}
	s := c.take(id)
	if s < 0 {
		return -1, ErrNoSpace
	}
	e := &c.ents[s]
	c.tick++
	e.lastUse = c.tick
	if e.res {
		return s, nil
	}
	now := sysNowUS()
	for c.live+e.size > c.budget {
		v := c.lru(now)
		if v < 0 {
			return -1, ErrNoSpace
		}
		c.drop(v)
		c.evict++
	}
	if c.top()+e.size > SPUCapacity && !c.compactNow(now) {
		for c.top()+e.size > SPUCapacity {
			v := c.lru(now)
			if v < 0 {
				return -1, ErrNoSpace
			}
			c.drop(v)
			c.evict++
		}
	}
	return s, c.upload(s, blob)
}

// compactNow uploads every resident sound again, packed, when none plays.
func (c *Cache) compactNow(now int64) bool {
	for _, si := range c.stack {
		if c.busy(&c.ents[si], now) {
			return false
		}
	}
	old := append(c.old[:0], c.stack...)
	c.old = old
	sysAdpcmInit()
	c.stack = c.stack[:0]
	c.live = 0
	for i := range c.ents {
		c.ents[i].res = false
	}
	for _, si := range old {
		if err := c.upload(int(si), nil); err != nil {
			break
		}
	}
	c.compact++
	return true
}

// Preload uploads a sound now (the caller waits for the read).
func (c *Cache) Preload(id SoundID) error { return c.ensure(id) }

// preloadGap is the most unwanted bytes PreloadMany reads between two
// wanted sounds to save a disc read.
const preloadGap = 64 << 10

// PreloadMany makes the sounds resident, as Preload does for each, with as
// few disc reads as it can: the sounds not yet resident are sorted by their
// place in the bank (ids is reordered) and each run that fits in buf, with
// gaps of at most 64 KB, is read at once into buf and uploaded from there.
// buf is only used during the call (any memory that is free; at least the
// largest sound). A sound that does not fit buf is read alone. The order of
// uploads (and so of evictions when the sounds do not all fit) is the
// bank's order. It returns the number of disc reads and the first error.
// Without a bank it is Preload for each sound.
func (c *Cache) PreloadMany(ids []SoundID, buf []byte) (reads int, err error) {
	n := 0
	for _, id := range ids {
		if id >= 0 && int(id) < c.Sounds() && !c.Resident(id) {
			ids[n] = id
			n++
		}
	}
	ids = ids[:n]
	if c.bank == nil {
		for _, id := range ids {
			if e := c.Preload(id); e != nil && err == nil {
				err = e
			}
		}
		return len(ids), err
	}
	b := c.bank
	for i := 1; i < len(ids); i++ { // insertion sort by offset
		for j := i; j > 0 && b.ix.Entry(int(ids[j])).Off < b.ix.Entry(int(ids[j-1])).Off; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
	if len(buf) > 0 {
		buf = buf[(64-int(uintptr(unsafe.Pointer(&buf[0]))%64))%64:]
	}
	for i := 0; i < len(ids); {
		e := b.ix.Entry(int(ids[i]))
		lo, hi := int(e.Off), int(e.Off+e.Size)
		j := i + 1
		for ; j < len(ids); j++ {
			f := b.ix.Entry(int(ids[j]))
			end := int(f.Off + f.Size)
			if int(f.Off) > hi+preloadGap || end-lo > len(buf) {
				break
			}
			hi = max(hi, end)
		}
		if hi-lo > len(buf) {
			if e := c.Preload(ids[i]); e != nil && err == nil {
				err = e
			}
			reads++
			i++
			continue
		}
		if e := b.readAt(buf[:hi-lo], int64(lo)); e != nil {
			if err == nil {
				err = e
			}
			i = j
			continue
		}
		reads++
		for k := i; k < j; k++ {
			f := b.ix.Entry(int(ids[k]))
			o := int(f.Off) - lo
			if _, e := c.ensureBlob(ids[k], buf[o:o+int(f.Size)]); e != nil && err == nil {
				err = e
			}
		}
		i = j
	}
	return reads, err
}

// PrefetchMax is the largest blob (bytes) Prefetch takes.
const PrefetchMax = 64 << 10

type prefetchState struct {
	active bool
	id     SoundID
	n      int
	buf    []byte
}

// Prefetch starts reading a sound from its bank without waiting for the
// disc (fio's asynchronous read); PollPrefetch, called each frame, uploads
// it when the read is done. It reports whether a read was started: not for
// a sound already in SPU RAM, over PrefetchMax bytes (use Preload), not from
// a bank, or while another prefetch is in flight.
func (c *Cache) Prefetch(id SoundID) bool {
	if id < 0 || int(id) >= c.Sounds() || c.pf.active || !ensure() || c.Resident(id) {
		return false
	}
	b, idx := c.source(id)
	if b == nil {
		return false
	}
	ent := b.ix.Entry(idx)
	n := int(ent.Size)
	if n > PrefetchMax {
		return false
	}
	if c.pf.buf == nil {
		if c.fixed {
			return false
		}
		c.pf.buf = alignedBuf(PrefetchMax)
	}
	if b.f.StartRead(c.pf.buf[:n], int64(ent.Off)) != nil {
		return false
	}
	c.pf.active, c.pf.id, c.pf.n = true, id, n
	return true
}

// source returns the bank and index of a sound read from a bank.
func (c *Cache) source(id SoundID) (*Bank, int) {
	if c.slotOf != nil {
		return c.bank, int(id)
	}
	if e := &c.ents[id]; e.raw == nil && e.bank != nil {
		return e.bank, e.idx
	}
	return nil, 0
}

// PrefetchBusy reports whether a prefetch read is in flight.
func (c *Cache) PrefetchBusy() bool { return c.pf.active }

// PollPrefetch finishes a started Prefetch whose read is done: the sound
// goes to SPU RAM (room is made like for Play). Call it once a frame.
func (c *Cache) PollPrefetch() {
	if !c.pf.active {
		return
	}
	b, _ := c.source(c.pf.id)
	done, err := b.f.ReadDone()
	if !done {
		return
	}
	c.pf.active = false
	if err != nil || c.Resident(c.pf.id) {
		return
	}
	c.ensureBlob(c.pf.id, c.pf.buf[:c.pf.n])
}

// Free drops a sound from SPU RAM (it stays registered).
func (c *Cache) Free(id SoundID) {
	if s := c.ref(id); s >= 0 && c.ents[s].res {
		c.drop(s)
	}
}

// Pan law: constant power, 33 steps.
var panL, panR [33]int32

func init() {
	for i := range panL {
		th := float64(i) * math.Pi / 64
		panL[i] = int32(math.Cos(th)*16383 + 0.5)
		panR[i] = int32(math.Sin(th)*16383 + 0.5)
	}
}

// Play starts a sound at volume vol (0..1) and pan (-1 left .. 1 right). The
// returned Voice is invalid when the sound was dropped (no free voice, no
// room, or the audio is not running).
func (c *Cache) Play(id SoundID, vol, pan float32) Voice {
	if id < 0 || int(id) >= c.Sounds() {
		return Voice{}
	}
	s, err := c.ensureBlob(id, nil)
	if err != nil {
		c.dropped++
		return Voice{}
	}
	e := &c.ents[s]
	now := sysNowUS()
	v := vol * master * fxVol
	if v > 1 {
		v = 1
	}
	pi := int((clampPan(pan)+1)*16 + 0.5)
	l := int(float32(panL[pi]) * v)
	r := int(float32(panR[pi]) * v)
	for try := 0; try < 4; try++ {
		ch := -1
		for i := firstVoice; i < firstVoice+Voices; i++ {
			if c.voices[i].end <= now && (ch < 0 || c.voices[i].end < c.voices[ch].end) {
				ch = i
			}
		}
		if ch < 0 {
			break
		}
		sysVoiceVol(ch, l, r)
		if got := sysPlay(ch, e.audID); got >= 0 {
			c.serial++
			c.voices[ch] = voiceState{end: now + e.durUS, serial: c.serial, ent: int32(s)}
			if end := now + e.durUS; end > e.busyEnd {
				e.busyEnd = end
			}
			return Voice{ch: int8(ch), serial: c.serial}
		}
		c.voices[ch].end = now + 50000
	}
	c.dropped++
	return Voice{}
}

func clampPan(p float32) float32 {
	if p < -1 {
		return -1
	}
	if p > 1 {
		return 1
	}
	return p
}

// Stop silences a voice (it keeps its voice until the sample's end).
func (c *Cache) Stop(v Voice) {
	if v.Valid() && c.voices[v.ch].serial == v.serial {
		sysVoiceVol(int(v.ch), 0, 0)
	}
}

// SetVoice changes a playing voice's volume and pan.
func (c *Cache) SetVoice(v Voice, vol, pan float32) {
	if !v.Valid() || c.voices[v.ch].serial != v.serial {
		return
	}
	x := vol * master * fxVol
	pi := int((clampPan(pan)+1)*16 + 0.5)
	sysVoiceVol(int(v.ch), int(float32(panL[pi])*x), int(float32(panR[pi])*x))
}

func fillCacheStats(s *Stats) {
	c := theCache
	if c == nil {
		return
	}
	now := sysNowUS()
	for i := firstVoice; i < firstVoice+Voices; i++ {
		if c.voices[i].end > now {
			s.VoicesBusy++
		}
	}
	s.SPUUsed, s.SPUTop = c.live, c.top()
	s.Evictions, s.Compactions, s.Dropped = c.evict, c.compact, c.dropped
}

var _ = snd.BlobHeader
