//go:build ps2

// audio on the ps2sdk audsrv IOP module alone: the music stream and the
// effect samples. Every call is a SIF RPC to audsrv (id 0x870884e) through
// clients of our own; the EE library libaudsrv is not used. The feeder
// thread (C only) moves PCM from a ring written by Go to
// audsrv's ring buffer, so music keeps playing while the frame loop is
// busy.
#define _EE
#define NEWLIB_PORT_AWARE
#include <kernel.h>
#include <sifrpc.h>
#include <iopheap.h>
#include <delaythread.h>
#include <string.h>
#include <stdint.h>

#define AUDSRV_IRX 0x870884e

enum {
	A_INIT = 0x00, A_SET_FORMAT = 0x03, A_PLAY_AUDIO = 0x04, A_STOP_AUDIO = 0x06,
	A_SET_VOLUME = 0x07, A_INIT_ADPCM = 0x16, A_SET_ADPCM_VOL = 0x19,
	A_AVAILABLE = 0x1a,
};

typedef struct {
	SifRpcClientData_t cd __attribute__((aligned(64)));
	unsigned int buf[2304] __attribute__((aligned(64)));
	int bound;
} rpc_t;

static rpc_t rpc_main, rpc_feed;

// One call at a time across both threads: the SIF RPC client code of the
// kernel library is not safe against two threads calling at once.
static int rpc_sema = -1;

static int rpc_bind(rpc_t *r) {
	memset(&r->cd, 0, sizeof(r->cd));
	r->bound = 0;
	for (int i = 0; i < 400; i++) {
		if (SifBindRpc(&r->cd, AUDSRV_IRX, 0) < 0) {
			return -1;
		}
		if (r->cd.server != 0) {
			r->bound = 1;
			return 0;
		}
		DelayThread(5000);
	}
	return -2;
}

// The reply word (buf[0]) of the call, or a negative error of ours.
static int rpc_call(rpc_t *r, int func, int sendbytes, int recvbytes) {
	if (!r->bound) {
		return -1000;
	}
	WaitSema(rpc_sema);
	int res = SifCallRpc(&r->cd, func, 0, r->buf, sendbytes, r->buf, recvbytes, NULL, NULL);
	int ret = res < 0 ? -1001 : (int)r->buf[0];
	SignalSema(rpc_sema);
	return ret;
}

// The EE half of audsrv's RPC pair: the IOP binds to this server when it
// initializes and loops until it finds it. Nothing is ever called on it
// (no callbacks are requested).
static SifRpcDataQueue_t cb_queue;
static SifRpcServerData_t cb_srv;
static unsigned char cb_buf[64] __attribute__((aligned(64)));
static unsigned char cb_stack[4096] __attribute__((aligned(16)));
static int cb_tid;

static void *cb_handler(int func, void *buf, int size) { return buf; }

static void cb_thread(void *arg) {
	SifSetRpcQueue(&cb_queue, GetThreadId());
	SifRegisterRpc(&cb_srv, AUDSRV_IRX, cb_handler, cb_buf, NULL, NULL, &cb_queue);
	SifRpcLoop(&cb_queue);
}

static int spawn(void (*fn)(void *), void *stack, int size, int prio) {
	ee_thread_t t;
	extern void *_gp;
	memset(&t, 0, sizeof(t));
	t.func = fn;
	t.stack = stack;
	t.stack_size = size;
	t.gp_reg = &_gp;
	t.initial_priority = prio;
	int tid = CreateThread(&t);
	if (tid < 0) {
		return tid;
	}
	if (StartThread(tid, NULL) < 0) {
		DeleteThread(tid);
		return -1;
	}
	return tid;
}

// Feeder state; rd/wr count stereo frames and never wrap (uint32).
static volatile uint32_t ring_rd, ring_wr;
static int16_t *ring;
static uint32_t ring_mask;
static volatile int feed_run, feed_on, feed_tid;
static volatile uint32_t underrun_frames, fed_frames, feed_wakes, feed_bytes_max;
static volatile int feed_err;
static unsigned char feed_stack[8192] __attribute__((aligned(16)));

// Fills audsrv's ring from the PCM ring. Silence goes in for what the PCM
// ring lacks, so the ring buffer never replays old data (audsrv does not
// notice an empty ring); the shortfall is counted while music is on.
static void feed_once(void) {
	rpc_t *r = &rpc_feed;
	for (int round = 0; round < 6; round++) {
		int avail = rpc_call(r, A_AVAILABLE, 4, 4);
		if (avail < 0) {
			feed_err = avail;
			feed_run = 0;
			return;
		}
		int frames = avail / 4;
		if (frames < 256) {
			return;
		}
		if (frames > 1024) {
			frames = 1024;
		}
		uint32_t rd = ring_rd, have = ring_wr - rd;
		int take = have < (uint32_t)frames ? (int)have : frames;
		int16_t *dst = (int16_t *)&r->buf[1];
		for (int i = 0; i < take; i++) {
			uint32_t k = ((rd + i) & ring_mask) * 2;
			dst[2 * i] = ring[k];
			dst[2 * i + 1] = ring[k + 1];
		}
		if (take < frames) {
			memset(dst + 2 * take, 0, (frames - take) * 4);
			if (feed_on) {
				underrun_frames += frames - take;
			}
		}
		ring_rd = rd + take;
		r->buf[0] = frames * 4;
		int sent = rpc_call(r, A_PLAY_AUDIO, 4 + frames * 4, 4);
		if (sent < 0) {
			feed_err = sent;
			feed_run = 0;
			return;
		}
		fed_frames += frames;
	}
}

static void feed_thread(void *arg) {
	while (feed_run) {
		feed_once();
		feed_wakes++;
		DelayThread(8000);
	}
	feed_tid = 0;
	ExitDeleteThread();
}

static void feed_stop(void) {
	if (feed_tid > 0) {
		feed_run = 0;
		TerminateThread(feed_tid);
		DeleteThread(feed_tid);
		feed_tid = 0;
	}
}

// Brings audsrv up after its IRX is loaded (and again after an IOP reset),
// in steps the Go side calls in order: prep (the old threads gone, RPC and
// IOP heap clients, the call semaphore), the EE server thread, the two
// clients, AUDSRV_INIT, the stream format (stereo 16 bit at rate), the
// sample list cleared.
int ps2go_aud_boot_prep(void) {
	feed_stop();
	if (cb_tid > 0) {
		TerminateThread(cb_tid);
		DeleteThread(cb_tid);
		SifRemoveRpc(&cb_srv, &cb_queue);
		SifRemoveRpcQueue(&cb_queue);
		cb_tid = 0;
	}
	SifInitRpc(0);
	SifInitIopHeap();
	if (rpc_sema >= 0) {
		DeleteSema(rpc_sema);
	}
	ee_sema_t sm;
	memset(&sm, 0, sizeof(sm));
	sm.init_count = 1;
	sm.max_count = 1;
	rpc_sema = CreateSema(&sm);
	return rpc_sema < 0 ? -9 : 0;
}

int ps2go_aud_boot_cb(void) {
	cb_tid = spawn(cb_thread, cb_stack, sizeof(cb_stack), 0x60);
	return cb_tid < 0 ? -10 : cb_tid;
}

int ps2go_aud_boot_bind(int feed) { return rpc_bind(feed ? &rpc_feed : &rpc_main) < 0 ? -11 : 0; }

int ps2go_aud_boot_init(void) {
	int r = rpc_call(&rpc_main, A_INIT, 64, 64);
	return r != 0 ? (r < 0 ? r : -12) : 0;
}

int ps2go_aud_boot_format(int rate) {
	rpc_main.buf[0] = rate;
	rpc_main.buf[1] = 16;
	rpc_main.buf[2] = 2;
	return rpc_call(&rpc_main, A_SET_FORMAT, 12, 4) != 0 ? -13 : 0;
}

int ps2go_aud_boot_adpcm(void) {
	rpc_main.buf[0] = 0;
	return rpc_call(&rpc_main, A_INIT_ADPCM, 4, 4);
}

// Starts the feeder thread on a ring of 1<<log2 stereo frames.
int ps2go_aud_feed_start(int16_t *pcm, int log2frames, int prio) {
	feed_stop();
	ring = pcm;
	ring_mask = (1u << log2frames) - 1;
	ring_rd = ring_wr = 0;
	underrun_frames = fed_frames = feed_wakes = 0;
	feed_err = 0;
	feed_run = 1;
	feed_tid = spawn(feed_thread, feed_stack, sizeof(feed_stack), prio);
	return feed_tid < 0 ? feed_tid : 0;
}

void ps2go_aud_feed_stop(void) { feed_stop(); }

int ps2go_aud_feed_alive(void) { return feed_tid > 0 && feed_run; }
int ps2go_aud_feed_err(void) { return feed_err; }
void ps2go_aud_feed_on(int on) { feed_on = on; }
uint32_t ps2go_aud_ring_rd(void) { return ring_rd; }
uint32_t ps2go_aud_ring_wr(void) { return ring_wr; }
void ps2go_aud_ring_commit(uint32_t wr) {
	__sync_synchronize();
	ring_wr = wr;
}

// Drops what the PCM ring holds: ring_wr = ring_rd with interrupts off, so
// the feeder cannot move ring_rd in between. Returns the new position.
uint32_t ps2go_aud_ring_flush(void) {
	int on = DIntr();
	uint32_t rd = ring_rd;
	ring_wr = rd;
	if (on) {
		EIntr();
	}
	return rd;
}
uint32_t ps2go_aud_underruns(void) { return underrun_frames; }
uint32_t ps2go_aud_fed(void) { return fed_frames; }
uint32_t ps2go_aud_wakes(void) { return feed_wakes; }

// Free bytes in audsrv's ring buffer, queried from the main thread.
int ps2go_aud_available(void) { return rpc_call(&rpc_main, A_AVAILABLE, 4, 4); }

// Stream volume (the SPU2 core 1 input), 0..0x3fff.
int ps2go_aud_set_volume(int v) {
	rpc_main.buf[0] = v;
	return rpc_call(&rpc_main, A_SET_VOLUME, 4, 4);
}

// Effect samples go through audsrv's own sample list: AUDSRV_LOAD_ADPCM
// moves a blob (16-byte header, ADPCM) from IOP memory to SPU RAM at the
// end of the list's last sample, AUDSRV_FREE_ADPCM takes one off the list,
// AUDSRV_PLAY_ADPCM starts one on a voice of core 1. The Go cache keeps a
// copy of the list, so it knows each address.
#define A_LOAD_ADPCM 0x17
#define A_PLAY_ADPCM 0x18
#define A_FREE_ADPCM 0x1c

// Loads run on a client of their own: AUDSRV_LOAD_ADPCM waits on the IOP
// for the SPU2 DMA (about 1 ms per 32 KB) and the call waits for it, as
// libaudsrv's does.
static rpc_t rpc_load;
static int load_res;
static void *stage, *stage_big, *stage_cur;
static int stage_size, stage_big_size;

// Binds the load client and takes the IOP staging buffer (size bytes, a
// multiple of 64). After an IOP reset the old buffers are gone with the
// heap.
int ps2go_spu_bind(void) {
	load_res = 0;
	return rpc_bind(&rpc_load) < 0 ? -30 : 0;
}

int ps2go_spu_stage(int size) {
	stage = SifAllocIopHeap(size);
	stage_big = 0;
	if (stage == 0) {
		stage_cur = 0;
		return -31;
	}
	stage_size = size;
	stage_cur = stage;
	return 0;
}

// Uses a buffer of size bytes for the next upload: the staging buffer, or
// a buffer of its own taken from the IOP heap for a larger blob (given
// back by ps2go_stage_release).
int ps2go_stage_take(int size) {
	if (stage == 0) {
		return -31;
	}
	if (size <= stage_size) {
		stage_cur = stage;
		return 0;
	}
	stage_big = SifAllocIopHeap(size);
	if (stage_big == 0) {
		stage_cur = stage;
		return -36;
	}
	stage_big_size = size;
	stage_cur = stage_big;
	return 0;
}

void ps2go_stage_release(void) {
	if (stage_big != 0) {
		SifFreeIopHeap(stage_big);
		stage_big = 0;
	}
	stage_cur = stage;
}

// Copies size bytes (16-byte aligned, a multiple of 16) from EE memory to
// the upload buffer at off (SIF DMA, waited for).
int ps2go_stage_copy(const void *data, int size, int off) {
	int lim = stage_cur == stage_big && stage_big != 0 ? stage_big_size : stage_size;
	if (stage_cur == 0 || size <= 0 || off < 0 || off + size > lim) {
		return -32;
	}
	SifDmaTransfer_t d;
	d.src = (void *)data;
	d.dest = (char *)stage_cur + off;
	d.size = size;
	d.attr = 0;
	int t, tries = 0;
	FlushCache(0);
	while ((t = SifSetDma(&d, 1)) == 0) {
		if (++tries > 100000) {
			return -33;
		}
	}
	for (tries = 0; SifDmaStat(t) >= 0; tries++) {
		if (tries > 50000000) {
			return -35;
		}
	}
	return 0;
}

// AUDSRV_LOAD_ADPCM of the size-byte blob in the upload buffer under id.
// ps2go_adpcm_load_poll returns its result: 1 when it ended well, a
// negative code when audsrv refused it (-4: no room in SPU RAM).
int ps2go_adpcm_load_start(int size, int id) {
	if (stage_cur == 0) {
		return -37;
	}
	rpc_load.buf[0] = (unsigned int)stage_cur;
	rpc_load.buf[1] = size;
	rpc_load.buf[2] = id;
	int r = rpc_call(&rpc_load, A_LOAD_ADPCM, 12, 16);
	if (r <= -1000) {
		return -38;
	}
	load_res = r == 0 ? 1 : (r < 0 ? r : -r);
	return 0;
}

int ps2go_adpcm_load_poll(void) { return load_res; }

int ps2go_adpcm_free(int id) {
	rpc_main.buf[0] = id;
	return rpc_call(&rpc_main, A_FREE_ADPCM, 4, 4);
}

// Sets the volumes of core 1 voice ch (0..0x3fff each).
int ps2go_aud_voice_vol(int ch, int l, int r) {
	rpc_main.buf[0] = ch;
	rpc_main.buf[1] = l;
	rpc_main.buf[2] = r;
	return rpc_call(&rpc_main, A_SET_ADPCM_VOL, 12, 4);
}

// Starts sample id on core 1 voice ch at volumes l and r: the voice's
// volumes first, then the key on. Returns ch, or a negative code (-7: the
// voice still plays).
int ps2go_adpcm_play(int ch, int id, int l, int r) {
	int v = ps2go_aud_voice_vol(ch, l, r);
	if (v != 0) {
		return v < 0 ? v : -v;
	}
	rpc_main.buf[0] = ch;
	rpc_main.buf[1] = id;
	int got = rpc_call(&rpc_main, A_PLAY_ADPCM, 8, 4);
	if (got == ch) {
		return ch;
	}
	return got < 0 ? got : -5;
}

// Priorities of the calling thread and of the feeder (diagnostics).
int ps2go_aud_prio(int feeder) {
	ee_thread_status_t st;
	int tid = feeder ? feed_tid : GetThreadId();
	if (tid <= 0 || ReferThreadStatus(tid, &st) < 0) {
		return -1;
	}
	return st.current_priority;
}
