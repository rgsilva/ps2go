//go:build ps2

package fio

/*
int ps2go_fio_init(void);
int ps2go_fio_open(const char *path);
int ps2go_fio_close(int fd);
int ps2go_fio_read(int fd, void *buf, int n);
int ps2go_fio_seek(int fd, int off, int whence);
*/
import "C"

import (
	"unsafe"

	"github.com/rgsilva/ps2go/sifrpc"
)

func sysGeneration() int { return sifrpc.Generation() }

func sysInit() int { return int(C.ps2go_fio_init()) }

func sysOpen(name string) int {
	b := make([]byte, len(name)+1)
	copy(b, name)
	return int(C.ps2go_fio_open((*C.char)(unsafe.Pointer(&b[0]))))
}

func sysClose(fd int) int { return int(C.ps2go_fio_close(C.int(fd))) }

func sysRead(fd int, p []byte) int {
	return int(C.ps2go_fio_read(C.int(fd), unsafe.Pointer(&p[0]), C.int(len(p))))
}

func sysSeek(fd int, off int64, whence int) int {
	return int(C.ps2go_fio_seek(C.int(fd), C.int(off), C.int(whence)))
}
