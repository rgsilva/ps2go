//go:build ps2

// fio on the ps2sdk file service (fileio.h, the IOP's FIO RPC).
#define _EE
#define NEWLIB_PORT_AWARE
#include <kernel.h>
#include <sifrpc.h>
#include <fileio.h>
#include <fileio-common.h>

// The file service's RPC client and semaphores (libkernel's fileio.c).
extern SifRpcClientData_t _fio_cd;
extern int _fio_io_sema;
extern int _fio_completion_sema;
extern int _fio_recv_data[512];
void _fio_intr(void);

// Binds the RPC client again; fioExit clears the binding an IOP reset left
// stale.
int ps2go_fio_init(void) {
	SifInitRpc(0);
	fioExit();
	return fioInit();
}

int ps2go_fio_open(const char *path) { return fioOpen(path, FIO_O_RDONLY); }

int ps2go_fio_close(int fd) { return fioClose(fd); }

int ps2go_fio_create(const char *path) { return fioOpen(path, FIO_O_WRONLY | FIO_O_CREAT | FIO_O_TRUNC); }

// fioWrite sends the unaligned head in the request and writes the cache
// back for the rest.
int ps2go_fio_write(int fd, const void *buf, int n) { return fioWrite(fd, buf, n); }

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

static struct _fio_lseek_arg seek_arg __attribute__((aligned(64)));

// A seek from the start that the file service does while the EE goes on
// (fioLseek always waits): the RPC of fioLseek in NOWAIT mode.
int ps2go_fio_seek_start(int fd, int off) {
	int r = fioInit();
	if (r < 0) {
		return r;
	}
	WaitSema(_fio_io_sema);
	WaitSema(_fio_completion_sema);
	seek_arg.p.fd = fd;
	seek_arg.offset = off;
	seek_arg.whence = FIO_SEEK_SET;
	r = sceSifCallRpc(&_fio_cd, FIO_F_LSEEK, SIF_RPC_M_NOWAIT, &seek_arg, sizeof seek_arg,
		_fio_recv_data, 4, (void *)_fio_intr, NULL);
	if (r < 0) {
		SignalSema(_fio_completion_sema);
	}
	SignalSema(_fio_io_sema);
	return r < 0 ? r : 0;
}

// 1 and the new offset (or the error) in *res when the started seek is
// done, else 0.
int ps2go_fio_seek_poll(int *res) {
	if (PollSema(_fio_completion_sema) < 0) {
		return 0;
	}
	SignalSema(_fio_completion_sema);
	*res = *(volatile int *)UNCACHED_SEG(&_fio_recv_data[0]);
	return 1;
}

int ps2go_fio_seek_wait(void) {
	WaitSema(_fio_completion_sema);
	SignalSema(_fio_completion_sema);
	return *(volatile int *)UNCACHED_SEG(&_fio_recv_data[0]);
}
