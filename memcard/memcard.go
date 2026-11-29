// Package memcard reads and writes small files on a memory card (the card in
// controller port 1 is mc0:) through the IOP's mcman and mcserv modules and
// the ps2sdk's libmc. Whole files only; every call waits for the card.
//
// Init loads the modules (after the pad's freesio2, which they sit on top
// of) and must be called once per IOP generation: ps2net.Load resets the
// IOP, so call Init after it. A save without an icon.sys shows in the
// console's browser as a damaged save; for settings that is acceptable.
package memcard

/*
#cgo LDFLAGS: -lmc
int ps2go_mc_init(void);
int ps2go_mc_info(int port, int slot, int *type);
int ps2go_mc_format(int port, int slot);
int ps2go_mc_mkdir(int port, int slot, const char *path);
int ps2go_mc_write(int port, int slot, const char *path, const void *data, int n);
int ps2go_mc_read(int port, int slot, const char *path, void *buf, int max);
*/
import "C"

import (
	"errors"
	"io/fs"
	"sync"
	"unsafe"

	"github.com/rgsilva/ps2go/sifrpc"
)

// Errors.
var (
	ErrNoCard      = errors.New("memcard: no memory card")
	ErrUnformatted = errors.New("memcard: the card is not formatted")
)

// Errno is a negative libmc/IOP error code.
type Errno int

func (e Errno) Error() string {
	switch e {
	case -4:
		return "memcard: no card"
	case -5:
		return "memcard: unformatted card"
	case -2:
		return "memcard: no such file"
	case -3:
		return "memcard: no space"
	}
	return "memcard: error " + itoa(int(e))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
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

var (
	mu   sync.Mutex
	gen  = -1
	port = 0
)

// Init loads the memory card modules from the console's ROM (XMCMAN and
// XMCSERV) and starts the library. The caller loads rom0:XSIO2MAN first and,
// if it uses the pad, rom0:XPADMAN: the card driver does not link against
// the embedded freesio2 (module load error -200), so freesio2 and freepad
// cannot be used together with the card.
func Init() error {
	mu.Lock()
	defer mu.Unlock()
	if gen == sifrpc.Generation() {
		return nil
	}
	if _, err := sifrpc.LoadModule("rom0:XMCMAN"); err != nil {
		return err
	}
	if _, err := sifrpc.LoadModule("rom0:XMCSERV"); err != nil {
		return err
	}
	if r := C.ps2go_mc_init(); r < 0 {
		return Errno(r)
	}
	gen = sifrpc.Generation()
	return nil
}

// Probe reports whether a formatted card is in port (0 or 1).
func Probe(p int) error {
	var typ C.int
	// The first call after a card change answers -1/-2: ask twice.
	r := C.ps2go_mc_info(C.int(p), 0, &typ)
	if r == -1 || r == 0 {
		return nil
	}
	if r == -2 {
		return ErrUnformatted
	}
	r = C.ps2go_mc_info(C.int(p), 0, &typ)
	if r == 0 || r == -1 {
		return nil
	}
	return ErrNoCard
}

// Format formats the card in port p. Every file on it is lost: a program
// calls it only on a card the user chose to format (the test harness's
// virtual card starts unformatted).
func Format(p int) error {
	if r := C.ps2go_mc_format(C.int(p), 0); r < 0 {
		return Errno(r)
	}
	return nil
}

// Mkdir creates a directory; an error from an existing one is not
// distinguished from the others, so a caller that writes into it afterwards
// ignores the result.
func Mkdir(p int, path string) error {
	b := append([]byte(path), 0)
	if r := C.ps2go_mc_mkdir(C.int(p), 0, (*C.char)(unsafe.Pointer(&b[0]))); r < 0 {
		return Errno(r)
	}
	return nil
}

// WriteFile writes data to path (for example "RO-PS2/settings.txt"),
// replacing the file.
func WriteFile(p int, path string, data []byte) error {
	b := append([]byte(path), 0)
	var d unsafe.Pointer
	if len(data) > 0 {
		d = unsafe.Pointer(&data[0])
	}
	r := C.ps2go_mc_write(C.int(p), 0, (*C.char)(unsafe.Pointer(&b[0])), d, C.int(len(data)))
	if r < 0 {
		return Errno(r)
	}
	if int(r) != len(data) {
		return errors.New("memcard: short write")
	}
	return nil
}

// ReadFile reads up to max bytes of path.
func ReadFile(p int, path string, max int) ([]byte, error) {
	b := append([]byte(path), 0)
	buf := make([]byte, max)
	r := C.ps2go_mc_read(C.int(p), 0, (*C.char)(unsafe.Pointer(&b[0])), unsafe.Pointer(&buf[0]), C.int(max))
	if r < 0 {
		if r == -4 || r == -2 {
			return nil, fs.ErrNotExist
		}
		return nil, Errno(r)
	}
	return buf[:r], nil
}
