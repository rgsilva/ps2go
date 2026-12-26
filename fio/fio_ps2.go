//go:build ps2

package fio

/*
int ps2go_fio_init(void);
int ps2go_fio_open(const char *path);
int ps2go_fio_close(int fd);
int ps2go_fio_create(const char *path);
int ps2go_fio_write(int fd, const void *buf, int n);
int ps2go_fio_dir(const char *path);
int ps2go_fio_read(int fd, void *buf, int n);
int ps2go_fio_seek(int fd, int off, int whence);
int ps2go_fio_read_start(int fd, void *buf, int n);
int ps2go_fio_read_poll(int *res);
int ps2go_fio_read_wait(void);
int ps2go_fio_seek_start(int fd, int off);
int ps2go_fio_seek_poll(int *res);
int ps2go_fio_seek_wait(void);
*/
import "C"

import (
	"unsafe"

	"github.com/rgsilva/ps2go/sifrpc"
	"github.com/rgsilva/ps2go/ticks"
)

func sysTicks() uint32 { return ticks.Now() }

func sysGeneration() int { return sifrpc.Generation() }

func sysInit() int { return int(C.ps2go_fio_init()) }

func sysOpen(name string) int {
	b := make([]byte, len(name)+1)
	copy(b, name)
	return int(C.ps2go_fio_open((*C.char)(unsafe.Pointer(&b[0]))))
}

func sysDir(name string) int {
	b := make([]byte, len(name)+1)
	copy(b, name)
	return int(C.ps2go_fio_dir((*C.char)(unsafe.Pointer(&b[0]))))
}

func sysCreate(name string) int {
	b := make([]byte, len(name)+1)
	copy(b, name)
	return int(C.ps2go_fio_create((*C.char)(unsafe.Pointer(&b[0]))))
}

func sysWrite(fd int, p []byte) int {
	return int(C.ps2go_fio_write(C.int(fd), unsafe.Pointer(&p[0]), C.int(len(p))))
}

func sysClose(fd int) int { return int(C.ps2go_fio_close(C.int(fd))) }

func sysRead(fd int, p []byte) int {
	return int(C.ps2go_fio_read(C.int(fd), unsafe.Pointer(&p[0]), C.int(len(p))))
}

func sysSeek(fd int, off int64, whence int) int {
	return int(C.ps2go_fio_seek(C.int(fd), C.int(off), C.int(whence)))
}

func sysReadStart(fd int, p []byte) int {
	return int(C.ps2go_fio_read_start(C.int(fd), unsafe.Pointer(&p[0]), C.int(len(p))))
}

// pollRes is not on the stack: a pointer passed to C would move a local to
// the heap.
var pollRes C.int

func sysReadPoll() (int, bool) {
	ok := C.ps2go_fio_read_poll(&pollRes) != 0
	return int(pollRes), ok
}

func sysReadWait() int { return int(C.ps2go_fio_read_wait()) }

func sysSeekStart(fd int, off int64) int { return int(C.ps2go_fio_seek_start(C.int(fd), C.int(off))) }

func sysSeekPoll() (int, bool) {
	ok := C.ps2go_fio_seek_poll(&pollRes) != 0
	return int(pollRes), ok
}

func sysSeekWait() int { return int(C.ps2go_fio_seek_wait()) }
