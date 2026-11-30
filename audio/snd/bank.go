package snd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sort"
	"strings"
)

// Sound effect archive ("RSND"). All numbers are little-endian.
//
//	0   "RSND"
//	4   u16 version (1), u16 count
//	8   u32 dirOff, u32 namesOff, u32 dataOff, u32 total size
//	32  ... directory (count * 24 bytes, sorted by name), names, pad, blobs
//
// Directory entry: u32 nameOff (from namesOff), u16 nameLen, u16 rate,
// u32 off, u32 size (a blob, from the file start), u32 frames, u32 flags
// (bit 0: loops).
//
// A blob is what audsrv uploads: a 16-byte header ("APCM", u8 1, u8 channels,
// u8 loop, u8 0, u32 pitch, u32 frames) and ADPCM blocks, padded with zero
// blocks so that the block bytes are a multiple of 64. Blobs start on 16.
const (
	BankMagic    = "RSND"
	BankHeader   = 32
	BankEntry    = 24
	BlobHeader   = 16
	BlobPadBytes = 64
)

// Key normalizes a sound name to the archive's lookup key: lower case,
// slashes, no "data/wav/" prefix, ".wav" suffix.
func Key(name string) string {
	n := strings.ToLower(strings.ReplaceAll(name, "\\", "/"))
	n = strings.TrimPrefix(n, "data/wav/")
	n = strings.TrimPrefix(n, "wav/")
	n = strings.TrimPrefix(n, "/")
	if !strings.HasSuffix(n, ".wav") {
		n += ".wav"
	}
	return n
}

// A Sound is one effect to put into an archive.
type Sound struct {
	Name   string // as Key makes it
	Rate   int    // sample rate of PCM
	PCM    []int16
	Looped bool
}

// Pitch is the SPU pitch value for a rate (0x1000 = 48000 Hz).
func Pitch(rate int) uint32 { return uint32(rate) * 4096 / 48000 }

// Blob builds the upload blob of a mono sound.
func Blob(s Sound) []byte {
	blocks := EncodeMono(s.PCM, s.Looped)
	if r := len(blocks) % BlobPadBytes; r != 0 {
		blocks = append(blocks, make([]byte, BlobPadBytes-r)...)
	}
	b := make([]byte, BlobHeader, BlobHeader+len(blocks))
	copy(b, "APCM")
	b[4], b[5] = 1, 1
	if s.Looped {
		b[6] = 1
	}
	binary.LittleEndian.PutUint32(b[8:], Pitch(s.Rate))
	binary.LittleEndian.PutUint32(b[12:], uint32(len(s.PCM)))
	return append(b, blocks...)
}

// BuildBank encodes the sounds into an archive.
func BuildBank(sounds []Sound) []byte {
	ss := append([]Sound(nil), sounds...)
	sort.Slice(ss, func(i, j int) bool { return ss[i].Name < ss[j].Name })
	var names []byte
	dir := make([]byte, 0, len(ss)*BankEntry)
	blobs := make([][]byte, len(ss))
	for i, s := range ss {
		blobs[i] = Blob(s)
	}
	dirOff := BankHeader
	namesOff := dirOff + len(ss)*BankEntry
	nameLens := 0
	for _, s := range ss {
		nameLens += len(s.Name)
	}
	dataOff := (namesOff + nameLens + 63) &^ 63
	off := dataOff
	for i, s := range ss {
		var e [BankEntry]byte
		binary.LittleEndian.PutUint32(e[0:], uint32(len(names)))
		binary.LittleEndian.PutUint16(e[4:], uint16(len(s.Name)))
		binary.LittleEndian.PutUint16(e[6:], uint16(s.Rate))
		binary.LittleEndian.PutUint32(e[8:], uint32(off))
		binary.LittleEndian.PutUint32(e[12:], uint32(len(blobs[i])))
		binary.LittleEndian.PutUint32(e[16:], uint32(len(s.PCM)))
		if s.Looped {
			binary.LittleEndian.PutUint32(e[20:], 1)
		}
		dir = append(dir, e[:]...)
		names = append(names, s.Name...)
		off += (len(blobs[i]) + 15) &^ 15
	}
	out := make([]byte, dataOff, off)
	copy(out, BankMagic)
	binary.LittleEndian.PutUint16(out[4:], 1)
	binary.LittleEndian.PutUint16(out[6:], uint16(len(ss)))
	binary.LittleEndian.PutUint32(out[8:], uint32(dirOff))
	binary.LittleEndian.PutUint32(out[12:], uint32(namesOff))
	binary.LittleEndian.PutUint32(out[16:], uint32(dataOff))
	binary.LittleEndian.PutUint32(out[20:], uint32(off))
	copy(out[dirOff:], dir)
	copy(out[namesOff:], names)
	for _, b := range blobs {
		out = append(out, b...)
		for len(out)%16 != 0 {
			out = append(out, 0)
		}
	}
	return out
}

// Entry is one directory entry of a parsed archive.
type Entry struct {
	Off, Size, Frames uint32
	Rate              uint16
	Loop              bool
}

// An Index is a parsed archive directory (the bytes before the blobs).
type Index struct {
	head    []byte
	count   int
	dirOff  int
	nameOff int
	Total   int
}

// ErrFormat is returned for data that is not an archive.
var ErrFormat = errors.New("snd: bad format")

// IndexSize returns how many bytes at the start of the file the index needs,
// from its first BankHeader bytes.
func IndexSize(h []byte) (int, error) {
	if len(h) < BankHeader || string(h[:4]) != BankMagic || binary.LittleEndian.Uint16(h[4:]) != 1 {
		return 0, ErrFormat
	}
	n := binary.LittleEndian.Uint32(h[16:])
	if n < BankHeader || n > maxIndex {
		return 0, ErrFormat
	}
	return int(n), nil
}

// Limits of an archive: index bytes, one blob (SPU RAM is 2 MB).
const (
	maxIndex = 1 << 24
	MaxBlob  = 2 << 20
)

// ParseIndex parses the first IndexSize bytes of an archive; it keeps head.
func ParseIndex(head []byte) (*Index, error) {
	n, err := IndexSize(head)
	if err != nil || len(head) < n {
		return nil, ErrFormat
	}
	le := binary.LittleEndian
	count, dirOff, nameOff, total := int64(le.Uint16(head[6:])), int64(le.Uint32(head[8:])), int64(le.Uint32(head[12:])), int64(le.Uint32(head[20:]))
	if dirOff+count*BankEntry > int64(n) || nameOff > int64(n) || total < int64(n) || total > 1<<31-1 {
		return nil, ErrFormat
	}
	ix := &Index{head: head[:n], count: int(count), dirOff: int(dirOff), nameOff: int(nameOff), Total: int(total)}
	// Every record: its name inside the index, a rate, its blob after the
	// index and inside the archive.
	for i := 0; i < ix.count; i++ {
		e := head[ix.dirOff+i*BankEntry:]
		r := ix.Entry(i)
		if nameOff+int64(le.Uint32(e))+int64(le.Uint16(e[4:])) > int64(n) || r.Rate == 0 ||
			int64(r.Off) < int64(n) || int64(r.Off)+int64(r.Size) > total || r.Size > MaxBlob {
			return nil, ErrFormat
		}
	}
	return ix, nil
}

// Len is the number of sounds.
func (ix *Index) Len() int { return ix.count }

func (ix *Index) name(i int) []byte {
	e := ix.head[ix.dirOff+i*BankEntry:]
	o := ix.nameOff + int(binary.LittleEndian.Uint32(e))
	return ix.head[o : o+int(binary.LittleEndian.Uint16(e[4:]))]
}

// NameBytes returns the key of sound i without a copy.
func (ix *Index) NameBytes(i int) []byte { return ix.name(i) }

// Name returns the key of sound i.
func (ix *Index) Name(i int) string { return string(ix.name(i)) }

// Entry returns the directory entry of sound i.
func (ix *Index) Entry(i int) Entry {
	e := ix.head[ix.dirOff+i*BankEntry:]
	return Entry{Off: binary.LittleEndian.Uint32(e[8:]), Size: binary.LittleEndian.Uint32(e[12:]),
		Frames: binary.LittleEndian.Uint32(e[16:]), Rate: binary.LittleEndian.Uint16(e[6:]),
		Loop: binary.LittleEndian.Uint32(e[20:])&1 != 0}
}

// Find returns the index of the sound with this key (see Key) or -1. It
// does not allocate.
func (ix *Index) Find(key string) int {
	lo, hi := 0, ix.count
	for lo < hi {
		m := (lo + hi) / 2
		n := ix.name(m)
		c := 0
		for i := 0; i < len(n) && i < len(key) && c == 0; i++ {
			if n[i] < key[i] {
				c = -1
			} else if n[i] > key[i] {
				c = 1
			}
		}
		if c == 0 {
			if len(n) < len(key) {
				c = -1
			} else if len(n) > len(key) {
				c = 1
			}
		}
		switch {
		case c == 0:
			return m
		case c < 0:
			lo = m + 1
		default:
			hi = m
		}
	}
	return -1
}

// FindBytes is Find with the key as bytes.
func (ix *Index) FindBytes(key []byte) int {
	lo, hi := 0, ix.count
	for lo < hi {
		m := (lo + hi) / 2
		switch c := bytes.Compare(ix.name(m), key); {
		case c == 0:
			return m
		case c < 0:
			lo = m + 1
		default:
			hi = m
		}
	}
	return -1
}
