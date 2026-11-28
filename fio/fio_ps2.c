//go:build ps2

// fio on the ps2sdk file service (fileio.h, the IOP's FIO RPC).
#define _EE
#define NEWLIB_PORT_AWARE
#include <kernel.h>
#include <sifrpc.h>
#include <fileio.h>

// Binds the RPC client again; fioExit clears the binding an IOP reset left
// stale.
int ps2go_fio_init(void) {
	SifInitRpc(0);
	fioExit();
	return fioInit();
}

int ps2go_fio_open(const char *path) { return fioOpen(path, FIO_O_RDONLY); }

int ps2go_fio_close(int fd) { return fioClose(fd); }

int ps2go_fio_read(int fd, void *buf, int n) { return fioRead(fd, buf, n); }

// whence: 0 start, 1 current, 2 end (the same numbers as FIO_SEEK_*).
int ps2go_fio_seek(int fd, int off, int whence) { return fioLseek(fd, off, whence); }
