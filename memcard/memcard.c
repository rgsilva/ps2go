//go:build ps2

// memcard on the ps2sdk libmc (the IOP's mcman and mcserv): every call waits
// for the card.
#define _EE
#define NEWLIB_PORT_AWARE
#include <kernel.h>
#include <sifrpc.h>
#include <libmc.h>
#include <io_common.h>

int ps2go_mc_init(void) {
	SifInitRpc(0);
	return mcInit(MC_TYPE_XMC);
}

// The sync result of the call just made.
static int mc_wait(void) {
	int cmd = 0, res = 0;
	mcSync(MC_WAIT, &cmd, &res);
	return res;
}

// 0: formatted card, same as the last call; -1: formatted card inserted;
// -2: unformatted; below -2: error or no card.
int ps2go_mc_info(int port, int slot, int *type) {
	int free = 0, format = 0;
	int r = mcGetInfo(port, slot, type, &free, &format);
	if (r < 0) return r;
	return mc_wait();
}

// Formats the card: every file on it is lost.
int ps2go_mc_format(int port, int slot) {
	int r = mcFormat(port, slot);
	if (r < 0) return r;
	return mc_wait();
}

int ps2go_mc_mkdir(int port, int slot, const char *path) {
	int r = mcMkDir(port, slot, path);
	if (r < 0) return r;
	return mc_wait();
}

// Writes the whole file (created or replaced); the byte count or a negative
// error.
int ps2go_mc_write(int port, int slot, const char *path, const void *data, int n) {
	int r = mcOpen(port, slot, path, FIO_O_WRONLY | FIO_O_CREAT | FIO_O_TRUNC);
	if (r < 0) return r;
	int fd = mc_wait();
	if (fd < 0) return fd;
	int total = 0;
	r = mcWrite(fd, data, n);
	if (r == 0) total = mc_wait();
	else total = r;
	mcClose(fd);
	mc_wait();
	return total;
}

// Reads up to max bytes; the byte count or a negative error.
int ps2go_mc_read(int port, int slot, const char *path, void *buf, int max) {
	int r = mcOpen(port, slot, path, FIO_O_RDONLY);
	if (r < 0) return r;
	int fd = mc_wait();
	if (fd < 0) return fd;
	int total = 0;
	r = mcRead(fd, buf, max);
	if (r == 0) total = mc_wait();
	else total = r;
	mcClose(fd);
	mc_wait();
	return total;
}
