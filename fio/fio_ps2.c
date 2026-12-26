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

// Opens and closes a directory: 0 when it is there, else the error.
int ps2go_fio_dir(const char *path) {
	int fd = fioDopen(path);
	if (fd < 0) {
		return fd;
	}
	fioDclose(fd);
	return 0;
}

int ps2go_fio_read(int fd, void *buf, int n) { return fioRead(fd, buf, n); }

// whence: 0 start, 1 current, 2 end (the same numbers as FIO_SEEK_*).
int ps2go_fio_seek(int fd, int off, int whence) { return fioLseek(fd, off, whence); }

// A read the file service does while the EE goes on: the block mode is
// only NOWAIT around the request and the checks of its end.
int ps2go_fio_read_start(int fd, void *buf, int n) {
	fioSetBlockMode(FIO_NOWAIT);
	int r = fioRead(fd, buf, n);
	fioSetBlockMode(FIO_WAIT);
	return r;
}

// 1 and the result in *res when the started read is done, else 0.
int ps2go_fio_read_poll(int *res) {
	fioSetBlockMode(FIO_NOWAIT);
	int r = fioSync(FIO_NOWAIT, res);
	fioSetBlockMode(FIO_WAIT);
	return r == FIO_COMPLETE;
}

int ps2go_fio_read_wait(void) {
	int res = 0;
	fioSetBlockMode(FIO_NOWAIT);
	fioSync(FIO_WAIT, &res);
	fioSetBlockMode(FIO_WAIT);
	return res;
}
