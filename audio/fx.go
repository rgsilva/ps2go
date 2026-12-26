package audio

import (
	"encoding/binary"
	"errors"
	"math"
	"unsafe"

	"github.com/rgsilva/ps2go/audio/snd"
	"github.com/rgsilva/ps2go/fio"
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

// LoadChunk is the most bytes one load step reads from the disc and moves to
// SPU RAM; the size of the cache's read buffer and of the IOP staging buffer.
const LoadChunk = 32 << 10

const (
	spuAlign = 64     // libsd moves 64-byte blocks: samples hold whole blocks
	lateUS   = 150000 // a play waiting for its upload is dropped after this
	loadQ    = 32     // upload requests waiting
	lateN    = 8      // plays waiting for their upload
	syncSpin = 2000000
	// transLimitUS bounds an upload that waits (start, then the end of the
	// SPU2 DMA: 32 KB take about 1 ms).
	transLimitUS = 1000000
)

type entry struct {
	sid     SoundID // NewBankCache: the sound in this slot
	name    string
	bank    *Bank
	idx     int
	raw     []byte
	size    int // ADPCM bytes (the blob without its header)
	pitch   int
	durUS   int64
	res     bool // in SPU RAM, playable
	loading bool // holds SPU RAM while its upload runs
	pinned  bool // never evicted
	ever    bool // was in SPU RAM before (caches without a bank)
	addr    int
	lastUse uint64
	busyEnd int64
}

// span is the SPU RAM a sample of size bytes holds.
func span(size int) int { return (size + spuAlign - 1) &^ (spuAlign - 1) }

type voiceState struct {
	end    int64
	serial uint32
	ent    int32
}

type latePlay struct {
	id       SoundID
	vol, pan float32
	until    int64
}

// loader is the upload in progress and the requests after it.
type loader struct {
	buf   []byte // LoadChunk bytes on a 64-byte boundary
	q     [loadQ]SoundID
	nq    int
	late  [lateN]latePlay
	done  [lateN]latePlay // late plays made, for TakeLate
	nDone int
	on    bool
	ent   int
	id    SoundID
	rf    *fio.File // file of the read in flight
	off   int64     // the sound's ADPCM data in its bank
	read  int       // data bytes read (or taken from a raw blob)
	sent  int       // data bytes in SPU RAM
	rOn   bool      // a disc read into buf is in flight
	rN    int
	orph  bool // the read in flight belongs to a dropped upload
	have  int  // bytes in buf waiting for the IOP copy
	at    int  // their offset in the sound
	tOn   bool // an SPU2 DMA is in flight
	tN    int
	frame int64 // Update count at the last DMA start
}

// A Cache holds effect samples in SPU RAM under a byte budget. A sound is
// registered once (no upload) and uploaded when first wanted. The cache
// places each sample itself (first the smallest free gap that fits, else the
// run of neighbouring samples whose newest use is the oldest, evicting only
// that run); playing, uploading and pinned samples are never evicted.
//
// Play never waits for the disc: a sound not in SPU RAM is queued for
// upload and played when the upload ends within 150 ms (counted as late),
// else not at all (counted as skipped). Uploads run in steps: Collect once a
// frame (at most one SPU2 DMA of LoadChunk bytes started per Update) and
// StartRead when the file service may read. Preload, Pin and PreloadMany
// upload at once and wait (for boot).
//
// Use one Cache per program. Sounds that loop are refused (Register,
// RegisterIndex and AddBlob return NoSound; a bank cache never plays one):
// a voice and its sample are free after the sound's length.
type Cache struct {
	base, end int // SPU RAM the cache manages
	ents      []entry
	at        []int32 // entries holding SPU RAM, by address
	live      int
	tick      uint64
	serial    uint32
	voices    [24]voiceState
	evict     int
	dropped   int
	loads     int
	reloads   int
	skipped   int
	late      int
	qlost     int
	stepMax   int64
	fixed     bool    // NewCacheN: the tables never grow
	bank      *Bank   // NewBankCache: SoundID i is the bank's sound i
	slotOf    []int16 // NewBankCache: sound -> entry, -1 none
	ever      []uint8 // NewBankCache: a bit per sound, set at its first upload
	ld        loader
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
	c := &Cache{base: spuBase, end: spuBase + budget&^(spuAlign-1), at: make([]int32, 0, 512)}
	c.ld.buf = alignedBuf(LoadChunk)
	for i := range c.ld.late {
		c.ld.late[i].id = NoSound
	}
	theCache = c
	return c
}

// NewCacheN is NewCache with room for at most max sounds made now: the
// cache allocates nothing afterwards (Register and AddBlob past max return
// NoSound).
func NewCacheN(budget, max int) *Cache {
	c := NewCache(budget)
	c.fixed = true
	c.ents = make([]entry, 0, max)
	c.at = make([]int32, 0, max)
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
	c.ever = make([]uint8, (b.Len()+7)/8)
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
// returns -1 when every slot holds a busy sound.
func (c *Cache) take(id SoundID) int {
	s := c.ref(id)
	if s >= 0 || c.slotOf == nil || id < 0 || int(id) >= len(c.slotOf) {
		return s
	}
	if n := len(c.ents); n < cap(c.ents) {
		c.ents = c.ents[:n+1]
		s = n
	} else {
		if s = c.victim(); s < 0 {
			return -1
		}
		c.slotOf[c.ents[s].sid] = -1
	}
	be := c.bank.ix.Entry(int(id))
	e := &c.ents[s]
	e.sid, e.bank, e.idx, e.size = id, c.bank, int(id), int(be.Size)-snd.BlobHeader
	e.pitch, e.durUS = int(snd.Pitch(int(be.Rate))), int64(be.Frames)*1000000/int64(be.Rate)+8000
	e.res, e.loading, e.pinned, e.addr, e.lastUse, e.busyEnd = false, false, false, 0, 0, 0
	c.slotOf[id] = int16(s)
	return s
}

// victim returns the slot to give again: the least recently used one not
// in SPU RAM, else the least recently used resident one that may go
// (dropped).
func (c *Cache) victim() int {
	best := -1
	for i := range c.ents {
		e := &c.ents[i]
		if !e.res && !e.loading && (best < 0 || e.lastUse < c.ents[best].lastUse) {
			best = i
		}
	}
	if best >= 0 {
		return best
	}
	now := sysNowUS()
	for i := range c.ents {
		e := &c.ents[i]
		if c.evictable(e, now) && (best < 0 || e.lastUse < c.ents[best].lastUse) {
			best = i
		}
	}
	if best >= 0 {
		c.drop(best)
		c.evict++
	}
	return best
}

func (c *Cache) evictable(e *entry, now int64) bool {
	return e.res && !e.pinned && !e.loading && e.busyEnd <= now
}

func cacheReboot() {
	if theCache != nil {
		theCache.reset()
	}
}

// reset forgets what is in SPU RAM (after audsrv started again). A read in
// flight finishes into the buffer and is thrown away.
func (c *Cache) reset() {
	for i := range c.ents {
		c.ents[i].res, c.ents[i].loading, c.ents[i].busyEnd = false, false, 0
	}
	c.at = c.at[:0]
	c.live = 0
	for i := range c.voices {
		c.voices[i] = voiceState{}
	}
	l := &c.ld
	if l.rOn {
		l.orph = true
	}
	l.on, l.tOn, l.have = false, false, 0
}

func (c *Cache) top() int {
	if n := len(c.at); n > 0 {
		e := &c.ents[c.at[n-1]]
		return e.addr + span(e.size) - c.base
	}
	return 0
}

func blobPitch(blob []byte) int {
	if len(blob) < snd.BlobHeader {
		return 0
	}
	return int(binary.LittleEndian.Uint32(blob[8:]))
}

// Register adds the sound called name from bank (no upload). It returns
// NoSound when the bank lacks it.
func (c *Cache) Register(b *Bank, name string) SoundID {
	i := b.Find(name)
	if i < 0 || b.ix.Entry(i).Loop {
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
	id := c.RegisterIndex(b, i)
	if id >= 0 {
		c.ents[id].name = b.Name(i)
	}
	return id
}

// blobLoops reports whether ADPCM blocks make a voice repeat.
func blobLoops(adpcm []byte) bool {
	for o := 1; o < len(adpcm); o += snd.BlockBytes {
		if adpcm[o]&snd.FlagRepeat != 0 {
			return true
		}
	}
	return false
}

// AddBlob registers a sound given as an upload blob (snd.Blob).
func (c *Cache) AddBlob(name string, blob []byte, rate, frames int) SoundID {
	if c.full() || c.slotOf != nil || len(blob) <= snd.BlobHeader || blobLoops(blob[snd.BlobHeader:]) {
		return NoSound
	}
	raw := alignedBuf(len(blob))
	copy(raw, blob)
	c.ents = append(c.ents, entry{name: name, raw: raw, size: len(blob) - snd.BlobHeader, pitch: blobPitch(blob),
		durUS: int64(frames)*1000000/int64(rate) + 8000})
	return SoundID(len(c.ents) - 1)
}

// RegisterIndex adds sound i of bank (no upload, no copy of its name).
// It returns NoSound when i is out of range or the cache is full.
func (c *Cache) RegisterIndex(b *Bank, i int) SoundID {
	if i < 0 || i >= b.Len() || b.ix.Entry(i).Loop {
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
	c.ents = append(c.ents, entry{bank: b, idx: i, size: int(e.Size) - snd.BlobHeader, pitch: int(snd.Pitch(int(e.Rate))),
		durUS: int64(e.Frames)*1000000/int64(e.Rate) + 8000})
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

// ---- SPU RAM placement ----

// place returns where need bytes go, evicting what it must, or -1. Without
// eviction it takes the smallest gap that fits; else the run of evictable
// neighbours (with the gaps around them) whose newest use is the oldest,
// fewer evicted bytes breaking a tie.
func (c *Cache) place(need int, now int64) int {
	n := len(c.at)
	bi, bj, bStart := -1, -1, 0
	var bNew uint64
	bEv, bGap := 0, 0
	for i := 0; i <= n; i++ {
		start := c.base
		if i > 0 {
			p := &c.ents[c.at[i-1]]
			start = p.addr + span(p.size)
		}
		var newest uint64
		ev, j, lim := 0, i, 0
		for {
			lim = c.end
			if j < n {
				lim = c.ents[c.at[j]].addr
			}
			if lim-start >= need {
				break
			}
			if j == n || !c.evictable(&c.ents[c.at[j]], now) {
				j = -1
				break
			}
			e := &c.ents[c.at[j]]
			newest = max(newest, e.lastUse)
			ev += span(e.size)
			j++
		}
		if j < 0 {
			continue
		}
		gap := lim - start
		better := bi < 0
		switch {
		case better:
		case ev == 0 && bEv == 0:
			better = gap < bGap
		case ev == 0 || bEv == 0:
			better = ev == 0
		default:
			better = newest < bNew || newest == bNew && ev < bEv
		}
		if better {
			bi, bj, bStart, bNew, bEv, bGap = i, j, start, newest, ev, gap
		}
	}
	if bi < 0 {
		return -1
	}
	for k := bi; k < bj; k++ {
		c.drop(int(c.at[bi]))
		c.evict++
	}
	return bStart
}

// hold gives entry s the SPU RAM at addr for its upload.
func (c *Cache) hold(s, addr int) {
	e := &c.ents[s]
	e.addr, e.loading, e.res = addr, true, false
	k := len(c.at)
	for k > 0 && c.ents[c.at[k-1]].addr > addr {
		k--
	}
	c.at = append(c.at, 0)
	copy(c.at[k+1:], c.at[k:])
	c.at[k] = int32(s)
	c.live += span(e.size)
}

// drop frees entry s's SPU RAM.
func (c *Cache) drop(s int) {
	e := &c.ents[s]
	if !e.res && !e.loading {
		return
	}
	for k, si := range c.at {
		if int(si) == s {
			copy(c.at[k:], c.at[k+1:])
			c.at = c.at[:len(c.at)-1]
			break
		}
	}
	e.res, e.loading = false, false
	c.live -= span(e.size)
}

// finish makes entry s playable and plays what waited for it.
func (c *Cache) finish(s int, id SoundID) {
	e := &c.ents[s]
	e.loading, e.res = false, true
	c.loads++
	if c.ever != nil {
		if c.ever[e.sid>>3]&(1<<(e.sid&7)) != 0 {
			c.reloads++
		}
		c.ever[e.sid>>3] |= 1 << (e.sid & 7)
	} else {
		if e.ever {
			c.reloads++
		}
		e.ever = true
	}
	now := sysNowUS()
	for i := range c.ld.late {
		p := &c.ld.late[i]
		if p.id != id {
			continue
		}
		p.id = NoSound
		if p.until >= now && c.Play(id, p.vol, p.pan).Valid() {
			c.late++
			if l := &c.ld; l.nDone < lateN {
				l.done[l.nDone] = *p
				l.done[l.nDone].id = id
				l.nDone++
			}
		}
	}
}

// ---- uploads that wait (boot) ----

func aligned16(p []byte) bool { return uintptr(unsafe.Pointer(&p[0]))%16 == 0 }

// transWait moves p to SPU RAM at addr and waits for the DMA, at most
// transLimitUS for each part.
func (c *Cache) transWait(p []byte, addr int) error {
	t := sysNowUS()
	for spin := 0; sysTrans(p, addr) != 0; spin++ {
		if spin > 1000 || sysNowUS()-t > transLimitUS || sysTransDone() < 0 {
			return ErrNoSpace
		}
	}
	trace("SPU2 DMA wait", false, 0)
	t = sysNowUS()
	polls := 0
	for sysTransDone() != 1 {
		polls++
		if polls > syncSpin || sysNowUS()-t > transLimitUS {
			trace("SPU2 DMA wait", true, -polls)
			return ErrDMA
		}
	}
	trace("SPU2 DMA wait", true, polls)
	return nil
}

// waitJob finishes the upload in progress (it shares the buffer and the
// DMA channel with an upload that waits).
func (c *Cache) waitJob() {
	l := &c.ld
	for spin := 0; (l.on || l.rOn) && spin < syncSpin; spin++ {
		c.step(true)
		if l.on && !l.rOn {
			c.StartRead()
		}
	}
}

// loadSync uploads entry s at once. blob is its upload blob, or nil to read
// it (from its bank or its own blob).
func (c *Cache) loadSync(s int, id SoundID, blob []byte) error {
	c.waitJob()
	e := &c.ents[s]
	c.tick++
	e.lastUse = c.tick
	if e.res {
		return nil
	}
	if e.loading {
		return ErrNoSpace
	}
	a := c.place(span(e.size), sysNowUS())
	if a < 0 {
		return ErrNoSpace
	}
	c.hold(s, a)
	var bankOff int64
	if blob == nil && e.raw == nil {
		bankOff = int64(e.bank.ix.Entry(e.idx).Off) + snd.BlobHeader
	}
	for off := 0; off < e.size; {
		n := min(LoadChunk, e.size-off)
		var p []byte
		switch {
		case blob != nil:
			p = blob[snd.BlobHeader+off : snd.BlobHeader+off+n]
		case e.raw != nil:
			p = e.raw[snd.BlobHeader+off : snd.BlobHeader+off+n]
		default:
			p = c.ld.buf[:n]
			if err := e.bank.readAt(p, bankOff+int64(off)); err != nil {
				c.drop(s)
				return err
			}
		}
		if !aligned16(p) {
			copy(c.ld.buf, p)
			p = c.ld.buf[:n]
		}
		if err := c.transWait(p, a+off); err != nil {
			c.drop(s)
			return err
		}
		off += n
	}
	c.finish(s, id)
	return nil
}

func (c *Cache) preload(id SoundID, blob []byte) error {
	if !ensure() {
		return ErrNotInit
	}
	if id < 0 || int(id) >= c.Sounds() {
		return ErrNoSpace
	}
	if c.loops(id) {
		return ErrLoop
	}
	s := c.take(id)
	if s < 0 {
		return ErrNoSpace
	}
	return c.loadSync(s, id, blob)
}

// Preload uploads a sound now (the caller waits for the read and the DMA).
func (c *Cache) Preload(id SoundID) error { return c.preload(id, nil) }

// Pin preloads a sound and keeps it in SPU RAM for good (interface sounds).
// Pin them first, at boot: they then sit at the bottom of SPU RAM.
func (c *Cache) Pin(id SoundID) error {
	if err := c.Preload(id); err != nil {
		return err
	}
	c.ents[c.ref(id)].pinned = true
	return nil
}

// Unpin lets a pinned sound be evicted again.
func (c *Cache) Unpin(id SoundID) {
	if s := c.ref(id); s >= 0 {
		c.ents[s].pinned = false
	}
}

// preloadGap is the most unwanted bytes PreloadMany reads between two
// wanted sounds to save a disc read.
const preloadGap = 64 << 10

// PreloadMany makes the sounds resident, as Preload does for each, with as
// few disc reads as it can: the sounds not yet resident are sorted by their
// place in the bank (ids is reordered) and each run that fits in buf, with
// gaps of at most 64 KB, is read at once into buf and uploaded from there.
// buf is only used during the call (any memory that is free; at least the
// largest sound). A sound that does not fit buf is read alone. It returns
// the number of disc reads and the first error. Without a bank it is
// Preload for each sound.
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
		c.waitJob()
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
			if e := c.preload(ids[k], buf[o:o+int(f.Size)]); e != nil && err == nil {
				err = e
			}
		}
		i = j
	}
	return reads, err
}

// ---- uploads in steps ----

// ErrLoop is returned for a sound that loops (not supported).
var ErrLoop = errors.New("audio: looping sound")

// loops reports whether a bank cache's sound id loops (other caches refuse
// such sounds when they are registered).
func (c *Cache) loops(id SoundID) bool { return c.slotOf != nil && c.bank.ix.Entry(int(id)).Loop }

// queued reports whether id waits for upload or is being uploaded.
func (c *Cache) queued(id SoundID) int {
	for i := 0; i < c.ld.nq; i++ {
		if c.ld.q[i] == id {
			return i
		}
	}
	return -1
}

// Request queues a sound for upload (no read now). It reports whether the
// sound is resident, uploading or queued.
func (c *Cache) Request(id SoundID) bool {
	if id < 0 || int(id) >= c.Sounds() || c.loops(id) {
		return false
	}
	if c.Resident(id) || c.ld.on && c.ld.id == id || c.queued(id) >= 0 {
		return true
	}
	if c.ld.nq == loadQ {
		c.qlost++
		return false
	}
	c.ld.q[c.ld.nq] = id
	c.ld.nq++
	return true
}

// want puts id first in the queue with a play waiting for it.
func (c *Cache) want(id SoundID, vol, pan float32) {
	l := &c.ld
	if !(l.on && l.id == id) {
		k := c.queued(id)
		if k < 0 {
			if l.nq == loadQ {
				l.nq-- // the oldest request at the end goes
				c.qlost++
			}
			k = l.nq
			l.nq++
		}
		copy(l.q[1:k+1], l.q[:k])
		l.q[0] = id
	}
	now := sysNowUS()
	w := 0
	for i := range l.late {
		p := &l.late[i]
		if p.id == id || p.id == NoSound || p.until < now {
			w = i
			break
		}
		if p.until < l.late[w].until {
			w = i
		}
	}
	p := &l.late[w]
	p.id, p.vol, p.pan, p.until = id, vol, pan, now+lateUS
}

// Waiting reports whether a play waits for an upload (the reads for it are
// urgent).
func (c *Cache) Waiting() bool {
	now := sysNowUS()
	for i := range c.ld.late {
		if p := &c.ld.late[i]; p.id != NoSound && p.until >= now {
			return true
		}
	}
	return false
}

// TakeLate returns a play made late (when its upload ended) since the last
// call, oldest first, or NoSound.
func (c *Cache) TakeLate() (id SoundID, vol, pan float32) {
	l := &c.ld
	if l.nDone == 0 {
		return NoSound, 0, 0
	}
	p := l.done[0]
	copy(l.done[:], l.done[1:l.nDone])
	l.nDone--
	return p.id, p.vol, p.pan
}

// next starts the upload of the first queued sound that can get SPU RAM.
func (c *Cache) next() {
	l := &c.ld
	for l.nq > 0 && !l.on {
		id := l.q[0]
		if c.Resident(id) {
			c.popQ()
			continue
		}
		s := c.take(id)
		if s < 0 {
			return // every slot busy: try again later
		}
		e := &c.ents[s]
		if e.loading {
			return
		}
		if span(e.size) > c.end-c.base {
			c.popQ()
			c.qlost++
			continue
		}
		a := c.place(span(e.size), sysNowUS())
		if a < 0 {
			return // the samples in the way play: try again later
		}
		c.popQ()
		c.hold(s, a)
		c.tick++
		e.lastUse = c.tick
		l.on, l.ent, l.id, l.read, l.sent, l.have = true, s, id, 0, 0, 0
		if e.raw == nil {
			l.off = int64(e.bank.ix.Entry(e.idx).Off) + snd.BlobHeader
		}
	}
}

func (c *Cache) popQ() {
	l := &c.ld
	copy(l.q[:], l.q[1:l.nq])
	l.nq--
}

// abort drops the upload in progress.
func (c *Cache) abort() {
	l := &c.ld
	if l.on {
		c.drop(l.ent)
	}
	l.on, l.have = false, 0
}

// StartRead starts the disc read the upload in progress needs next, when
// the file service is free. It reports whether it started one.
func (c *Cache) StartRead() bool {
	l := &c.ld
	if !l.on {
		c.next()
	}
	if !l.on || l.rOn || l.have > 0 || l.tOn && l.sent+l.tN >= c.ents[l.ent].size {
		return false
	}
	e := &c.ents[l.ent]
	if e.raw != nil || l.read >= e.size || fio.Busy() {
		return false
	}
	n := min(LoadChunk, e.size-l.read)
	f := e.bank.f
	if err := f.StartRead(l.buf[:n], l.off+int64(l.read)); err != nil {
		if errors.Is(err, fio.ErrReset) && e.bank.reopen() == nil {
			return false
		}
		if !errors.Is(err, fio.ErrBusy) {
			c.abort()
		}
		return false
	}
	l.rOn, l.rf, l.rN, l.at = true, f, n, l.read
	l.read += n
	return true
}

// Collect advances the uploads: finishes a read that is done, an SPU2 DMA
// that is done, starts the next DMA (at most one per Update) and the next
// queued upload. It never waits. Call it once a frame.
func (c *Cache) Collect() { c.step(false) }

func (c *Cache) step(force bool) {
	l := &c.ld
	if !l.on && l.nq == 0 && !l.rOn {
		return
	}
	t0 := sysNowUS()
	if l.rOn {
		if done, err := l.rf.ReadDone(); done {
			l.rOn = false
			switch {
			case l.orph:
				l.orph = false
			case err != nil:
				c.abort()
			default:
				l.have = l.rN
			}
		}
	}
	if !l.on && ensure() {
		c.next()
	}
	if l.on && l.tOn && sysTransDone() == 1 {
		l.tOn = false
		l.sent += l.tN
		if l.sent >= c.ents[l.ent].size {
			l.on = false
			c.finish(l.ent, l.id)
			if !l.on {
				c.next()
			}
		}
	}
	if l.on && !l.tOn && (force || l.frame != updCount) {
		e := &c.ents[l.ent]
		var p []byte
		at := 0
		if e.raw != nil && l.read < e.size {
			n := min(LoadChunk, e.size-l.read)
			at = l.read
			p = e.raw[snd.BlobHeader+at : snd.BlobHeader+at+n]
			if !aligned16(p) {
				copy(l.buf, p)
				p = l.buf[:n]
			}
		} else if l.have > 0 {
			p, at = l.buf[:l.have], l.at
		}
		if p != nil && sysTrans(p, e.addr+at) == 0 {
			l.tOn, l.tN, l.frame, l.have = true, len(p), updCount, 0
			if e.raw != nil {
				l.read += len(p)
			}
		}
	}
	if d := sysNowUS() - t0; d > c.stepMax {
		c.stepMax = d
	}
}

// Prefetch queues a sound for upload and starts its read when it can (see
// Request and StartRead). It reports whether a read was started.
func (c *Cache) Prefetch(id SoundID) bool {
	if !c.Request(id) || !ensure() {
		return false
	}
	return c.StartRead()
}

// PrefetchBusy reports whether an upload is in progress or queued.
func (c *Cache) PrefetchBusy() bool { return c.ld.on || c.ld.nq > 0 }

// PollPrefetch is Collect then StartRead, for programs without a read
// arbiter. Call it once a frame.
func (c *Cache) PollPrefetch() {
	c.Collect()
	c.StartRead()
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

// Play starts a sound at volume vol (0..1) and pan (-1 left .. 1 right). A
// sound not in SPU RAM is queued for upload and the returned Voice is
// invalid (the play happens late if the upload ends soon); so is it when no
// voice is free or the audio is not running.
func (c *Cache) Play(id SoundID, vol, pan float32) Voice {
	if id < 0 || int(id) >= c.Sounds() || c.loops(id) {
		return Voice{}
	}
	if !ensure() {
		c.dropped++
		return Voice{}
	}
	s := c.ref(id)
	if s < 0 || !c.ents[s].res {
		c.skipped++
		c.want(id, vol, pan)
		return Voice{}
	}
	e := &c.ents[s]
	c.tick++
	e.lastUse = c.tick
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
		if got := sysPlayAt(ch, e.addr, e.pitch, l, r); got >= 0 {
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
	s.Evictions, s.Dropped = c.evict, c.dropped
	s.Loads, s.Reloads, s.Skipped, s.Late, s.LoadQueueLost = c.loads, c.reloads, c.skipped, c.late, c.qlost
	s.LoadStepMaxUS = c.stepMax
}
