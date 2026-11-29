// Package debug prints text on the screen (libdebug) and on the serial port.
package debug

/*
#define _EE
#include <stdlib.h>
#include <debug.h>
#include <sio.h>

// scr_printf is printf-formatted; print the text as an argument so that a
// '%' in it is not a directive.
static void scr_puts(const char *s) {
	scr_printf("%s", s);
}

// serial_write sends n bytes through a static buffer (cut at 511).
static void serial_write(const char *s, int n) {
	static char buf[512];
	if (n > 511) {
		n = 511;
	}
	for (int i = 0; i < n; i++) {
		buf[i] = s[i];
	}
	buf[n] = 0;
	sio_putsn(buf);
}
*/
import "C"
import (
	"fmt"
	"unsafe"
)

func Init() {
	C.init_scr()
}

// Printf formats and prints on the screen and on the serial port (emulator
// log, harness).
func Printf(format string, args ...interface{}) {
	str := C.CString(fmt.Sprintf(format, args...))
	C.scr_puts(str)
	C.sio_putsn(str)
	C.free(unsafe.Pointer(str))
}

// Serialf formats and prints on the serial port only.
func Serialf(format string, args ...interface{}) {
	str := C.CString(fmt.Sprintf(format, args...))
	C.sio_putsn(str)
	C.free(unsafe.Pointer(str))
}

// SerialBytes writes b on the serial port without allocating (Serialf
// formats and allocates). At most 511 bytes go out.
func SerialBytes(b []byte) {
	if len(b) == 0 {
		return
	}
	C.serial_write((*C.char)(unsafe.Pointer(&b[0])), C.int(len(b)))
}

func Clear() {
	C.scr_clear()
}
