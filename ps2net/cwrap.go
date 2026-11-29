package ps2net

/*
int ps2go_send(int fd, const void *buf, int len, int flags);
int ps2go_recv(int fd, void *buf, int len, int flags);
int ps2go_ready(int fd, int want);
*/
import "C"

import (
	"io"
	"unsafe"
)

var ioEOF = io.EOF

func cint(n int) C.int { return C.int(n) }

func cready(fd, want int) C.int { return C.ps2go_ready(C.int(fd), C.int(want)) }

func crecv(fd int, p unsafe.Pointer, n int) int {
	return int(C.ps2go_recv(C.int(fd), p, C.int(n), 0))
}

func csend(fd int, p unsafe.Pointer, n int) int {
	return int(C.ps2go_send(C.int(fd), p, C.int(n), 0))
}
