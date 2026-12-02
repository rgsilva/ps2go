package audio

import (
	"errors"
	"io"
	"unsafe"

	"github.com/rgsilva/ps2go/audio/snd"
	"github.com/rgsilva/ps2go/fio"
)

// A Bank is a sound effect archive (snd.BuildBank) on host: or cdrom0:. Only
// its index is in memory; samples are read when a Cache needs them.
type Bank struct {
	path    string
	f       *fio.File
	ix      *snd.Index
	scratch []byte
}

// alignedBuf returns n bytes starting on a 64-byte boundary.
func alignedBuf(n int) []byte {
	b := make([]byte, n+64)
	off := int((64 - uintptr(unsafe.Pointer(&b[0]))%64) % 64)
	return b[off : off+n]
}

// OpenBank opens an archive and reads its index.
func OpenBank(path string) (*Bank, error) {
	f, err := fio.Open(path)
	if err != nil {
		return nil, err
	}
	var h [snd.BankHeader]byte
	if _, err := f.ReadAt(h[:], 0); err != nil && err != io.EOF {
		f.Close()
		return nil, err
	}
	n, err := snd.IndexSize(h[:])
	if err != nil || int64(n) > f.Size() {
		f.Close()
		return nil, ErrFormat
	}
	head := make([]byte, n)
	if _, err := f.ReadAt(head, 0); err != nil && err != io.EOF {
		f.Close()
		return nil, err
	}
	ix, err := snd.ParseIndex(head)
	if err != nil || int64(ix.Total) > f.Size() {
		f.Close()
		return nil, ErrFormat
	}
	b := &Bank{path: path, f: f, ix: ix}
	max := 0
	for i := 0; i < ix.Len(); i++ {
		if s := int(ix.Entry(i).Size); s > max {
			max = s
		}
	}
	b.scratch = alignedBuf(max)
	return b, nil
}

// Close closes the file.
func (b *Bank) Close() error { return b.f.Close() }

// Len is the number of sounds; Name the key of one.
func (b *Bank) Len() int          { return b.ix.Len() }
func (b *Bank) Name(i int) string { return b.ix.Name(i) }

// NameBytes is sound i's key without a copy (valid while b is open).
func (b *Bank) NameBytes(i int) []byte { return b.ix.NameBytes(i) }
func (b *Bank) Find(name string) int   { return b.ix.Find(snd.Key(name)) }

// FindKey returns the index of the sound whose key (snd.Key) is key, or -1.
// It does not allocate.
func (b *Bank) FindKey(key []byte) int { return b.ix.FindBytes(key) }

// read returns the blob of sound i in the bank's scratch buffer (valid until
// the next read).
func (b *Bank) read(i int) ([]byte, error) {
	e := b.ix.Entry(i)
	p := b.scratch[:e.Size]
	if err := b.readAt(p, int64(e.Off)); err != nil {
		return nil, err
	}
	return p, nil
}

// readAt fills p from the archive at off, opening the file again after an
// IOP reset.
func (b *Bank) readAt(p []byte, off int64) error {
	_, err := b.f.ReadAt(p, off)
	if errors.Is(err, fio.ErrReset) {
		// The IOP was reset since the file was opened.
		b.f.Close()
		f, oerr := fio.Open(b.path)
		if oerr != nil {
			return oerr
		}
		b.f = f
		_, err = b.f.ReadAt(p, off)
	}
	if err != nil && err != io.EOF {
		return err
	}
	return nil
}
