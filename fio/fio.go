// Package fio reads files from the console's devices through the IOP's
// file service (ps2sdk fileio, FIO RPC): host: (PCSX2's host filesystem,
// ps2link), cdrom0: (the disc) and mass: (a USB drive, once package usbmass
// has loaded its modules). Read-only.
//
// A path is "<device>:<name>". For cdrom0: slashes become backslashes, the
// name is upper-cased and ";1" is appended when there is no version, so
// "cdrom0:data/map.bin" opens "\DATA\MAP.BIN;1". On mass: (FAT) names do
// not depend on case.
//
// Reads go straight into the caller's slice: the IOP moves the 64-byte
// aligned middle by DMA and the library copies the unaligned head and tail.
//
// An IOP reset (sifrpc.ResetAndPatchIOP) invalidates the RPC client and
// every open file: fio binds again on the next call and a File opened before
// the reset returns ErrReset.
package fio

import (
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync"
)

// ErrReset is returned by a File that was opened before an IOP reset.
var ErrReset = errors.New("fio: file invalidated by an IOP reset")

// ErrBusy is StartRead's error while another file's started read is not
// finished; the caller tries again later.
var ErrBusy = errors.New("fio: file service busy")

// maxChunk is the largest transfer of one RPC.
const maxChunk = 1 << 20

// A device maps a path prefix to the name the IOP's ioman wants. errno
// turns its own error codes into the common ones: a file that is not there
// (PCSX2's host: says I/O error, the disc driver says -1, the FAT driver
// gives FatFs's FR_NO_FILE and FR_NO_PATH) becomes -2, a drive that is
// not mounted (FR_NOT_ENABLED) -19.
type device struct {
	prefix string
	path   func(name string) string
	errno  func(Errno) Errno
}

var devices = []device{
	{"host:", func(n string) string { return "host:" + n }, missing(-5)},
	{"cdrom0:", cdromPath, missing(-1)},
	{"mass:", func(n string) string { return "mass:" + n }, massErrno},
}

func missing(code Errno) func(Errno) Errno {
	return func(e Errno) Errno {
		if e == code {
			return errNotFound
		}
		return e
	}
}

func massErrno(e Errno) Errno {
	switch e {
	case -4, -5:
		return errNotFound
	case -12:
		return errNoDevice
	}
	return e
}

func cdromPath(name string) string {
	name = strings.ToUpper(strings.ReplaceAll(name, "/", "\\"))
	if !strings.HasPrefix(name, "\\") {
		name = "\\" + name
	}
	if !strings.Contains(name, ";") {
		name += ";1"
	}
	return "cdrom0:" + name
}

func findDevice(path string) *device {
	for i := range devices {
		if strings.HasPrefix(path, devices[i].prefix) {
			return &devices[i]
		}
	}
	return nil
}

// Errno is a negative IOP error code as the file service returns it.
type Errno int

func (e Errno) Error() string {
	switch e {
	case -2:
		return "no such file"
	case -5:
		return "I/O error"
	case -13:
		return "permission denied"
	case -19:
		return "no such device"
	case -21:
		return "is a directory"
	}
	return "IOP error " + itoa(int(e))
}

const (
	errNotFound Errno = -2
	errNoDevice Errno = -19
)

// Is reports whether e means a missing file or device.
func (e Errno) Is(target error) bool {
	return (e == errNotFound || e == errNoDevice) && target == fs.ErrNotExist
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i, neg := len(b), n < 0
	if neg {
		n = -n
	}
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// mu serializes the RPC client, which has one channel.
var (
	mu    sync.Mutex
	bound = -1 // the IOP generation the client is bound to
)

// bind makes the RPC client usable for the current IOP generation.
func bind() error {
	if g := sysGeneration(); g != bound {
		if r := sysInit(); r < 0 {
			return &fs.PathError{Op: "init", Path: "fio", Err: Errno(r)}
		}
		bound = g
	}
	return nil
}

// A File is an open file. It is safe for concurrent use.
type File struct {
	fd     int
	gen    int
	path   string
	size   int64
	pos    int64 // offset for Read
	fdpos  int64 // the file service's own offset
	closed bool

	// Started read (StartRead): state, wanted length, result, and the
	// destination, kept reachable until ReadDone collects the read.
	astate uint8
	alen   int
	ares   int
	abuf   []byte
}

// Started read states.
const (
	readIdle = iota
	readBusy
	readDone
)

// inflight is the file whose started read the file service is doing; one
// at a time.
var inflight *File

// settle waits for the started read, if any, and keeps its result: the
// file service handles one request at a time.
func settle() {
	if inflight == nil {
		return
	}
	inflight.ares = sysReadWait()
	inflight.astate = readDone
	inflight = nil
}

// Open opens the named file for reading.
func Open(path string) (*File, error) {
	dev := findDevice(path)
	if dev == nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: errors.New("unknown device")}
	}
	mu.Lock()
	defer mu.Unlock()
	settle()
	if err := bind(); err != nil {
		return nil, err
	}
	fd := sysOpen(dev.path(path[len(dev.prefix):]))
	if fd < 0 {
		return nil, &fs.PathError{Op: "open", Path: path, Err: dev.errno(Errno(fd))}
	}
	size := sysSeek(fd, 0, io.SeekEnd)
	if size < 0 {
		sysClose(fd)
		return nil, &fs.PathError{Op: "seek", Path: path, Err: Errno(size)}
	}
	if r := sysSeek(fd, 0, io.SeekStart); r < 0 {
		sysClose(fd)
		return nil, &fs.PathError{Op: "seek", Path: path, Err: Errno(r)}
	}
	return &File{fd: fd, gen: bound, path: path, size: int64(size)}, nil
}

// Dir reports nil when the named directory is there.
func Dir(path string) error {
	dev := findDevice(path)
	if dev == nil {
		return &fs.PathError{Op: "opendir", Path: path, Err: errors.New("unknown device")}
	}
	mu.Lock()
	defer mu.Unlock()
	settle()
	if err := bind(); err != nil {
		return err
	}
	if r := sysDir(dev.path(path[len(dev.prefix):])); r < 0 {
		return &fs.PathError{Op: "opendir", Path: path, Err: dev.errno(Errno(r))}
	}
	return nil
}

// ReadFile reads the whole named file.
func ReadFile(path string) ([]byte, error) {
	f, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, f.size)
	if _, err := f.ReadAt(buf, 0); err != nil && err != io.EOF {
		return nil, err
	}
	return buf, nil
}

// Size returns the file's length in bytes.
func (f *File) Size() int64 { return f.size }

func (f *File) usable(op string) error {
	if f.closed {
		return &fs.PathError{Op: op, Path: f.path, Err: fs.ErrClosed}
	}
	if f.gen != sysGeneration() {
		return &fs.PathError{Op: op, Path: f.path, Err: ErrReset}
	}
	return nil
}

// fill reads len(p) bytes at off; p must lie inside the file.
func (f *File) fill(p []byte, off int64) error {
	if f.fdpos != off {
		if r := sysSeek(f.fd, off, io.SeekStart); r < 0 {
			return &fs.PathError{Op: "seek", Path: f.path, Err: Errno(r)}
		}
		f.fdpos = off
	}
	for done := 0; done < len(p); {
		n := len(p) - done
		if n > maxChunk {
			n = maxChunk
		}
		r := sysRead(f.fd, p[done:done+n])
		if r < 0 {
			f.fdpos = -1
			return &fs.PathError{Op: "read", Path: f.path, Err: Errno(r)}
		}
		if r == 0 {
			f.fdpos = -1
			return &fs.PathError{Op: "read", Path: f.path, Err: io.ErrUnexpectedEOF}
		}
		done += r
		f.fdpos += int64(r)
	}
	return nil
}

// Read implements io.Reader.
func (f *File) Read(p []byte) (int, error) {
	mu.Lock()
	defer mu.Unlock()
	settle()
	if err := f.usable("read"); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if f.pos >= f.size {
		return 0, io.EOF
	}
	if rest := f.size - f.pos; int64(len(p)) > rest {
		p = p[:rest]
	}
	if err := f.fill(p, f.pos); err != nil {
		return 0, err
	}
	f.pos += int64(len(p))
	return len(p), nil
}

// ReadAt implements io.ReaderAt. It does not move the Read offset.
func (f *File) ReadAt(p []byte, off int64) (int, error) {
	mu.Lock()
	defer mu.Unlock()
	settle()
	if err := f.usable("read"); err != nil {
		return 0, err
	}
	if off < 0 {
		return 0, &fs.PathError{Op: "read", Path: f.path, Err: errors.New("negative offset")}
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= f.size {
		return 0, io.EOF
	}
	short := false
	if rest := f.size - off; int64(len(p)) > rest {
		p, short = p[:rest], true
	}
	if err := f.fill(p, off); err != nil {
		return 0, err
	}
	if short {
		return len(p), io.EOF
	}
	return len(p), nil
}

// Seek implements io.Seeker.
func (f *File) Seek(offset int64, whence int) (int64, error) {
	mu.Lock()
	defer mu.Unlock()
	if err := f.usable("seek"); err != nil {
		return 0, err
	}
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += f.pos
	case io.SeekEnd:
		offset += f.size
	default:
		return 0, &fs.PathError{Op: "seek", Path: f.path, Err: errors.New("invalid whence")}
	}
	if offset < 0 {
		return 0, &fs.PathError{Op: "seek", Path: f.path, Err: errors.New("negative position")}
	}
	f.pos = offset
	return offset, nil
}

// Close implements io.Closer.
func (f *File) Close() error {
	mu.Lock()
	defer mu.Unlock()
	settle()
	if f.closed {
		return &fs.PathError{Op: "close", Path: f.path, Err: fs.ErrClosed}
	}
	f.closed = true
	if f.gen != sysGeneration() {
		return nil
	}
	if r := sysClose(f.fd); r < 0 {
		return &fs.PathError{Op: "close", Path: f.path, Err: Errno(r)}
	}
	return nil
}

// StartRead begins reading len(p) bytes at off into p and returns without
// waiting for them; ReadDone reports when they are there. p must lie
// inside the file, hold at most 1 MiB and stay untouched until ReadDone
// says done. The file service does one request at a time: StartRead never
// waits for another file's started read and returns ErrBusy instead (see
// Busy); the other calls of this package wait for it.
func (f *File) StartRead(p []byte, off int64) error {
	mu.Lock()
	defer mu.Unlock()
	if f.astate != readIdle {
		return &fs.PathError{Op: "read", Path: f.path, Err: errors.New("read already started")}
	}
	if !pollInflight() {
		return &fs.PathError{Op: "read", Path: f.path, Err: ErrBusy}
	}
	if err := f.usable("read"); err != nil {
		return err
	}
	if off < 0 || len(p) == 0 || len(p) > maxChunk || off+int64(len(p)) > f.size {
		return &fs.PathError{Op: "read", Path: f.path, Err: errors.New("bad range")}
	}
	if f.fdpos != off {
		if r := sysSeek(f.fd, off, io.SeekStart); r < 0 {
			f.fdpos = -1
			return &fs.PathError{Op: "seek", Path: f.path, Err: Errno(r)}
		}
	}
	if r := sysReadStart(f.fd, p); r < 0 {
		f.fdpos = -1
		return &fs.PathError{Op: "read", Path: f.path, Err: Errno(r)}
	}
	f.fdpos = off + int64(len(p))
	f.astate, f.alen, f.abuf = readBusy, len(p), p
	inflight = f
	return nil
}

// Busy reports whether the file service is doing a started read: another
// StartRead, ReadAt, Read, Open or Close would wait for it. It does not
// wait. A read found finished is kept for its file's ReadDone and the
// service is free at once.
func Busy() bool {
	mu.Lock()
	defer mu.Unlock()
	return !pollInflight()
}

// pollInflight reports whether the service is free; a finished started read
// is kept for its file's ReadDone. mu is held.
func pollInflight() bool {
	if inflight == nil {
		return true
	}
	r, ok := sysReadPoll()
	if !ok {
		return false
	}
	inflight.ares, inflight.astate = r, readDone
	inflight = nil
	return true
}

// ReadDone reports whether the read StartRead began has finished, and its
// error once it has. It does not wait.
func (f *File) ReadDone() (bool, error) {
	mu.Lock()
	defer mu.Unlock()
	if f.astate == readBusy {
		if inflight != f {
			return true, &fs.PathError{Op: "read", Path: f.path, Err: ErrReset}
		}
		r, ok := sysReadPoll()
		if !ok {
			return false, nil
		}
		f.ares, f.astate = r, readDone
		inflight = nil
	}
	if f.astate != readDone {
		return true, &fs.PathError{Op: "read", Path: f.path, Err: errors.New("no read started")}
	}
	f.astate, f.abuf = readIdle, nil
	if f.ares != f.alen {
		f.fdpos = -1
		if f.ares < 0 {
			return true, &fs.PathError{Op: "read", Path: f.path, Err: Errno(f.ares)}
		}
		return true, &fs.PathError{Op: "read", Path: f.path, Err: io.ErrUnexpectedEOF}
	}
	return true, nil
}
