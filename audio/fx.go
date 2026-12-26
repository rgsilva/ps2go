package audio

import (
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

// LoadChunk is the most bytes one load step reads from the disc and copies
// to the IOP; the size of the cache's read buffer.
const LoadChunk = 32 << 10

const (
	spuAlign  = 16       // ADPCM blocks: audsrv puts a sample right after the one before
	stageSize = 64 << 10 // IOP staging buffer; a larger blob gets an IOP buffer of its own
	lateUS    = 150000   // a play waiting for its upload is dropped after this
	loadQ     = 32       // upload requests waiting
	lateN     = 8        // plays waiting for their upload
	syncSpin  = 2000000
	// loadLimitUS bounds a load that waits for audsrv (the SPU2 DMA of
	// 230 KB takes a few ms).
	loadLimitUS = 1000000
	// A staged upload that finds no room waits stealUS for the samples
	// that play to end, then silences their voices; it is dropped after
	// roomWaitUS (room held by pinned samples).
	stealUS    = 100000
	roomWaitUS = 2000000
	flushStep  = 16 // samples given back to audsrv per Collect after a flush
)

type entry struct {
	sid     SoundID // NewBankCache: the sound in this slot
	name    string
	bank    *Bank
	idx     int
	raw     []byte // AddBlob: the blob, padded to whole ADPCM blocks
	size    int    // ADPCM bytes (the blob without its header)
	durUS   int64
	res     bool   // in SPU RAM, playable
	loading bool   // its upload runs
	held    bool   // in audsrv's list (c.at)
	doomed  bool   // flushed: still in audsrv's list, given back in steps
	pinned  bool   // never evicted
	ever    bool   // was in SPU RAM before (caches without a bank)
	aid     uint32 // its id in audsrv's list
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

// loader is the upload in progress and the requests after it. An upload
// reads its blob into buf in chunks, copies each to the IOP buffer, then
// asks audsrv to load it once room is made.
type loader struct {
	buf    []byte // LoadChunk bytes on a 64-byte boundary
	q      [loadQ]SoundID
	nq     int
	late   [lateN]latePlay
	done   [lateN]latePlay // late plays made, for TakeLate
	nDone  int
	on     bool
	ent    int
	id     SoundID
	rf     *fio.File // file of the read in flight
	off    int64     // the sound's blob (header included) in its bank
	total  int       // blob bytes to move
	read   int       // bytes read (or taken from a raw blob)
	staged int       // bytes in the IOP buffer
	rOn    bool      // a disc read into buf is in flight
	rN     int
	orph   bool // the read in flight belongs to a dropped upload
	have   int  // bytes in buf waiting for the IOP copy
	at     int  // their offset in the blob
	lOn    bool // audsrv's load runs
	waitOn bool // the staged upload waits for room since waitAt
	waitAt int64
}

// A Cache holds effect samples in SPU RAM under a byte budget, through
// audsrv's sample list. A sound is registered once (no upload) and uploaded
// when first wanted.
//
// audsrv puts each sample right after the last one in its list, and the
// room of a sample taken off the list comes back only once no sample after
// it is left. So the cache fills SPU RAM from the bottom up; when a sample
// does not fit, it flushes: every sample from the top down to the first
// one that plays, uploads or is pinned leaves SPU RAM at once (counted as
// evictions; they are uploaded again when next played). Samples that play
// are never overwritten while they are heard: an upload that finds no room
// waits 100 ms for them to end, then silences them (counted as stolen).
// Only an upload a play waits for (or Preload) flushes: one from Request
// or Prefetch that finds no room is dropped (counted as lost).
//
// Play never waits for the disc: a sound not in SPU RAM is queued for
// upload and played when the upload ends within 150 ms (counted as late),
// else not at all (counted as skipped). Uploads run in steps: Collect once a
// frame and StartRead when the file service may read. Preload, Pin and
// PreloadMany upload at once and wait (for boot).
//
// Use one Cache per program. Sounds that loop are refused (Register,
// RegisterIndex and AddBlob return NoSound; a bank cache never plays one):
// a voice and its sample are free after the sound's length.
type Cache struct {
	base, end int // SPU RAM the cache manages
	ents      []entry
	at        []int32 // entries in audsrv's list, in its order (by address)
	live      int
	doomedN   int
	aid       uint32
	tick      uint64
	serial    uint32
	voices    [24]voiceState
	evict     int
	flushes   int
	stolen    int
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
	c.ents[s] = entry{sid: id, bank: c.bank, idx: int(id), size: int(be.Size) - snd.BlobHeader,
		durUS: int64(be.Frames)*1000000/int64(be.Rate) + 8000}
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
		if !e.res && !e.loading && !e.held && (best < 0 || e.lastUse < c.ents[best].lastUse) {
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

// reset forgets what is in SPU RAM (after audsrv started again with an
// empty list). A read in flight finishes into the buffer and is thrown
// away.
func (c *Cache) reset() {
	for i := range c.ents {
		e := &c.ents[i]
		e.res, e.loading, e.held, e.doomed, e.busyEnd = false, false, false, false, 0
	}
	c.at = c.at[:0]
	c.live, c.doomedN = 0, 0
	for i := range c.voices {
		c.voices[i] = voiceState{}
	}
	l := &c.ld
	if l.rOn {
		l.orph = true
	}
	l.on, l.lOn, l.waitOn, l.have = false, false, false, 0
}

// top is the address audsrv gives the next sample: the end of the last one
// in its list.
func (c *Cache) top() int {
	if n := len(c.at); n > 0 {
		e := &c.ents[c.at[n-1]]
		return e.addr + span(e.size)
	}
	return c.base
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
	size := len(blob) - snd.BlobHeader
	raw := alignedBuf(snd.BlobHeader + span(size))
	copy(raw, blob)
	c.ents = append(c.ents, entry{name: name, raw: raw, size: size, durUS: int64(frames)*1000000/int64(rate) + 8000})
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
	c.ents = append(c.ents, entry{bank: b, idx: i, size: int(e.Size) - snd.BlobHeader,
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

// ---- SPU RAM: a copy of audsrv's list ----

// place returns where need bytes go (the top of the list), flushing what it
// must, or -1. A flush marks every sample from the top down to the first
// one that may not go as gone and gives them back to audsrv from the top
// (flushStep a call); until the last of them is given back nothing is
// placed.
func (c *Cache) place(need int, now int64, mayFlush bool) int {
	if c.doomedN > 0 {
		c.freeDoomed(flushStep)
		if c.doomedN > 0 {
			return -1
		}
	}
	if t := c.top(); t+need <= c.end || !mayFlush {
		if t+need <= c.end {
			return t
		}
		return -1
	}
	k := c.floor(now)
	lim := c.base
	if k > 0 {
		e := &c.ents[c.at[k-1]]
		lim = e.addr + span(e.size)
	}
	if lim+need > c.end || k == len(c.at) {
		return -1
	}
	c.doom(k)
	c.freeDoomed(flushStep)
	if c.doomedN > 0 {
		return -1
	}
	return c.top()
}

// floor is the index in c.at above which every sample may go.
func (c *Cache) floor(now int64) int {
	k := len(c.at)
	for k > 0 && c.evictable(&c.ents[c.at[k-1]], now) {
		k--
	}
	return k
}

// doom marks the samples from c.at[k] up as gone.
func (c *Cache) doom(k int) {
	for _, si := range c.at[k:] {
		e := &c.ents[si]
		e.res, e.doomed = false, true
		c.doomedN++
		c.evict++
	}
	c.flushes++
}

// Flush drops every sample above the highest one that plays, uploads or
// is pinned, at once (for a load screen: a call to audsrv per sample). The
// next uploads then go right above the pinned sounds. It returns how many
// samples went.
func (c *Cache) Flush() int {
	if !ensure() {
		return 0
	}
	k := c.floor(sysNowUS())
	n := len(c.at) - k
	if n > 0 {
		c.doom(k)
	}
	c.freeDoomed(len(c.at))
	return n
}

// steal silences the voices that play samples above the first pinned one
// from the top, so a flush may take them. A silenced voice reads on until
// an end flag; audsrv refuses its channel until then.
func (c *Cache) steal(now int64) {
	k := len(c.at)
	for k > 0 && !c.ents[c.at[k-1]].pinned && !c.ents[c.at[k-1]].loading {
		k--
	}
	for i := firstVoice; i < firstVoice+Voices; i++ {
		v := &c.voices[i]
		if v.end <= now {
			continue
		}
		e := &c.ents[v.ent]
		if !e.held || e.pinned || e.loading || !c.above(int(v.ent), k) {
			continue
		}
		sysVoiceVol(i, 0, 0)
		v.end = now
		e.busyEnd = now
		c.stolen++
	}
}

// above reports whether entry s is in c.at at k or after.
func (c *Cache) above(s, k int) bool {
	for _, si := range c.at[k:] {
		if int(si) == s {
			return true
		}
	}
	return false
}

// freeDoomed gives up to n flushed samples back to audsrv, from the top.
func (c *Cache) freeDoomed(n int) {
	for ; n > 0 && c.doomedN > 0 && len(c.at) > 0; n-- {
		s := int(c.at[len(c.at)-1])
		if !c.ents[s].doomed {
			return
		}
		c.drop(s)
	}
}

// hold puts entry s in the list at addr (the top) for its load.
func (c *Cache) hold(s, addr int) {
	e := &c.ents[s]
	c.aid++
	if c.aid == 0 {
		c.aid = 1
	}
	e.addr, e.held, e.aid = addr, true, c.aid
	c.at = append(c.at, int32(s))
	c.live += span(e.size)
}

// unhold takes entry s off the list copy (audsrv has no sample for it).
func (c *Cache) unhold(s int) {
	e := &c.ents[s]
	if !e.held {
		return
	}
	for k, si := range c.at {
		if int(si) == s {
			copy(c.at[k:], c.at[k+1:])
			c.at = c.at[:len(c.at)-1]
			break
		}
	}
	e.held = false
	c.live -= span(e.size)
}

// drop takes entry s's sample off audsrv's list.
func (c *Cache) drop(s int) {
	e := &c.ents[s]
	if !e.held || e.loading {
		return
	}
	sysFree(int(e.aid))
	if e.doomed {
		e.doomed = false
		c.doomedN--
	}
	e.res = false
	c.unhold(s)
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

// waitJob finishes the upload in progress (it shares the buffers with an
// upload that waits).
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
	c.freeDoomed(len(c.at))
	e := &c.ents[s]
	c.tick++
	e.lastUse = c.tick
	if e.res {
		return nil
	}
	if e.loading || e.doomed || span(e.size) > c.end-c.base {
		return ErrNoSpace
	}
	total := snd.BlobHeader + span(e.size)
	if sysStageTake(total) != 0 {
		return ErrNoSpace
	}
	var bankOff int64
	if blob == nil && e.raw == nil {
		bankOff = int64(e.bank.ix.Entry(e.idx).Off)
	}
	for off := 0; off < total; {
		n := min(LoadChunk, total-off)
		var p []byte
		switch {
		case blob != nil:
			p = blob[off:min(off+n, len(blob))]
		case e.raw != nil:
			p = e.raw[off : off+n]
		default:
			p = c.ld.buf[:n]
			if err := e.bank.readAt(p, bankOff+int64(off)); err != nil {
				sysStageRelease()
				return err
			}
		}
		if len(p) < n || !aligned16(p) {
			k := copy(c.ld.buf, p)
			clear(c.ld.buf[k:n])
			p = c.ld.buf[:n]
		}
		if sysStage(p, off) != 0 {
			sysStageRelease()
			return ErrDMA
		}
		off += n
	}
	a := c.place(span(e.size), sysNowUS(), true)
	if a < 0 {
		sysStageRelease()
		return ErrNoSpace
	}
	c.hold(s, a)
	if sysLoadStart(total, int(e.aid)) != 0 {
		c.unhold(s)
		sysStageRelease()
		return ErrDMA
	}
	e.loading = true
	trace("audsrv load wait", false, 0)
	t := sysNowUS()
	for polls := 0; ; polls++ {
		r := sysLoadPoll()
		if r == 1 {
			trace("audsrv load wait", true, polls)
			break
		}
		if r < 0 {
			trace("audsrv load wait", true, r)
			e.loading = false
			c.unhold(s)
			sysStageRelease()
			return ErrNoSpace
		}
		if polls > syncSpin || sysNowUS()-t > loadLimitUS {
			// The load still runs: the loader ends it later.
			trace("audsrv load wait", true, -polls)
			l := &c.ld
			l.on, l.ent, l.id, l.total, l.staged, l.read, l.have, l.lOn, l.waitOn = true, s, id, total, total, total, 0, true, false
			return ErrDMA
		}
	}
	sysStageRelease()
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

// Preload uploads a sound now (the caller waits for the read and the load).
func (c *Cache) Preload(id SoundID) error { return c.preload(id, nil) }

// Pin preloads a sound and keeps it in SPU RAM for good (interface sounds).
// Pin them first, at boot: they then sit at the bottom of SPU RAM, below
// what a flush takes.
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

// wanted reports whether a play waits for id's upload.
func (c *Cache) wanted(id SoundID, now int64) bool {
	for i := range c.ld.late {
		if p := &c.ld.late[i]; p.id == id && p.until >= now {
			return true
		}
	}
	return false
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

// next starts the upload of the first queued sound that can get a slot.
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
		if e.loading || e.doomed {
			return
		}
		total := snd.BlobHeader + span(e.size)
		if span(e.size) > c.end-c.base || sysStageTake(total) != 0 {
			c.popQ()
			c.qlost++
			continue
		}
		c.popQ()
		c.tick++
		e.lastUse, e.loading = c.tick, true
		l.on, l.ent, l.id, l.total, l.read, l.staged, l.have, l.lOn, l.waitOn = true, s, id, total, 0, 0, 0, false, false
		if e.raw == nil {
			l.off = int64(e.bank.ix.Entry(e.idx).Off)
		}
	}
}

func (c *Cache) popQ() {
	l := &c.ld
	copy(l.q[:], l.q[1:l.nq])
	l.nq--
}

// abort drops the upload in progress (before its load).
func (c *Cache) abort() {
	l := &c.ld
	if l.on {
		c.ents[l.ent].loading = false
		c.unhold(l.ent)
		sysStageRelease()
	}
	if l.rOn {
		l.orph = true
	}
	l.on, l.lOn, l.waitOn, l.have = false, false, false, 0
}

// StartRead starts the disc read the upload in progress needs next, when
// the file service is free. It reports whether it started one.
func (c *Cache) StartRead() bool {
	l := &c.ld
	if !l.on {
		c.next()
	}
	if !l.on || l.rOn || l.have > 0 || l.lOn {
		return false
	}
	e := &c.ents[l.ent]
	if e.raw != nil || l.read >= l.total || fio.Busy() {
		return false
	}
	n := min(LoadChunk, l.total-l.read)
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

// Collect advances the uploads: finishes a read that is done, copies it to
// the IOP, starts audsrv's load when the blob is there and room is made,
// ends a load that is done, starts the next queued upload. It never waits.
// Call it once a frame.
func (c *Cache) Collect() { c.step(false) }

func (c *Cache) step(force bool) {
	l := &c.ld
	if !l.on && l.nq == 0 && !l.rOn && c.doomedN == 0 {
		return
	}
	t0 := sysNowUS()
	c.advance()
	if d := sysNowUS() - t0; d > c.stepMax {
		c.stepMax = d
	}
}

func (c *Cache) advance() {
	l := &c.ld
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
	if c.doomedN > 0 {
		c.freeDoomed(flushStep)
	}
	if !l.on && ensure() {
		c.next()
	}
	if !l.on {
		return
	}
	e := &c.ents[l.ent]
	if !l.lOn && l.staged < l.total {
		var p []byte
		at := 0
		if e.raw != nil {
			n := min(LoadChunk, l.total-l.read)
			at = l.read
			p = e.raw[at : at+n]
		} else if l.have > 0 {
			p, at = l.buf[:l.have], l.at
		}
		if p != nil {
			if !aligned16(p) {
				copy(l.buf, p)
				p = l.buf[:len(p)]
			}
			if sysStage(p, at) != 0 {
				c.abort()
				return
			}
			l.staged += len(p)
			l.have = 0
			if e.raw != nil {
				l.read += len(p)
			}
		}
	}
	if !l.lOn && l.staged >= l.total {
		now := sysNowUS()
		urgent := c.wanted(l.id, now)
		a := c.place(span(e.size), now, urgent)
		if a < 0 {
			switch {
			case !urgent:
				// A request no play waits for does not flush.
				c.qlost++
				c.abort()
			case !l.waitOn:
				l.waitOn, l.waitAt = true, now
			case now-l.waitAt > roomWaitUS:
				c.qlost++
				c.abort()
			case now-l.waitAt > stealUS:
				c.steal(now)
			}
			return
		}
		c.hold(l.ent, a)
		if sysLoadStart(l.total, int(e.aid)) != 0 {
			c.abort()
			return
		}
		l.lOn = true
	}
	if l.lOn {
		switch r := sysLoadPoll(); {
		case r == 1:
			l.lOn, l.on = false, false
			sysStageRelease()
			c.finish(l.ent, l.id)
			if !l.on {
				c.next()
			}
		case r < 0:
			c.qlost++
			c.abort()
		}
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

// Pan law: constant power, 33 steps.
var panL, panR [33]int32

func init() {
	for i := range panL {
		th := float64(i) * math.Pi / 64
		panL[i] = int32(math.Cos(th)*16383 + 0.5)
		panR[i] = int32(math.Sin(th)*16383 + 0.5)
	}
}

// Free drops a sound from SPU RAM (it stays registered).
func (c *Cache) Free(id SoundID) {
	if s := c.ref(id); s >= 0 && c.ents[s].res {
		c.drop(s)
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
	l, r := volumes(vol, pan)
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
		if sysPlay(ch, int(e.aid), l, r) == ch {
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

// volumes is the voice's left and right volume (0..0x3fff) for vol and pan.
func volumes(vol, pan float32) (int, int) {
	v := vol * master * fxVol
	if v > 1 {
		v = 1
	}
	if v < 0 {
		v = 0
	}
	pi := int((clampPan(pan)+1)*16 + 0.5)
	return int(float32(panL[pi]) * v), int(float32(panR[pi]) * v)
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
	l, r := volumes(vol, pan)
	sysVoiceVol(int(v.ch), l, r)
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
	s.SPUUsed, s.SPUTop = c.live, c.top()-c.base
	s.Evictions, s.Flushes, s.Stolen, s.Dropped = c.evict, c.flushes, c.stolen, c.dropped
	s.Loads, s.Reloads, s.Skipped, s.Late, s.LoadQueueLost = c.loads, c.reloads, c.skipped, c.late, c.qlost
	s.LoadStepMaxUS = c.stepMax
}
