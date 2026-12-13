package ps2net

/*
int ps2go_send(int fd, const void *buf, int len, int flags);
int ps2go_recv(int fd, void *buf, int len, int flags);
int ps2go_ready(int fd, int want);
int ps2go_connect_start(int fd, unsigned int ip, unsigned short port);
int ps2go_sockerr(int fd);
*/
import "C"

import (
	"io"
	"unsafe"
)

var ioEOF = io.EOF

func cint(n int) C.int { return C.int(n) }

func cready(fd, want int) C.int { return C.ps2go_ready(C.int(fd), C.int(want)) }

func cconnectStart(fd int, ip, port uint32) C.int {
	return C.ps2go_connect_start(C.int(fd), C.uint(ip), C.ushort(port))
}

func csockerr(fd int) C.int { return C.ps2go_sockerr(C.int(fd)) }

func crecv(fd int, p unsafe.Pointer, n int) int {
	return int(C.ps2go_recv(C.int(fd), p, C.int(n), 0))
}

func csend(fd int, p unsafe.Pointer, n int) int {
	return int(C.ps2go_send(C.int(fd), p, C.int(n), 0))
}
