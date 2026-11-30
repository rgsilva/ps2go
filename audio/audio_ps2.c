//go:build ps2

// audio on the ps2sdk audsrv IOP module. Every call is a SIF RPC to audsrv
// (id 0x870884e) through clients of our own; the EE library libaudsrv is not
// used. The feeder thread (C only) moves PCM from a ring written by Go to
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
	A_SET_VOLUME = 0x07, A_INIT_ADPCM = 0x16, A_LOAD_ADPCM = 0x17,
	A_PLAY_ADPCM = 0x18, A_SET_ADPCM_VOL = 0x19, A_AVAILABLE = 0x1a,
	A_FREE_ADPCM = 0x1c,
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

// Brings audsrv up after its IRX is loaded (and again after an IOP reset):
// the EE server, our clients, AUDSRV_INIT, the stream format (stereo 16 bit
// at rate), the sample list cleared, the stream volume at zero.
int ps2go_aud_boot(int rate) {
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
	cb_tid = spawn(cb_thread, cb_stack, sizeof(cb_stack), 0x60);
	if (cb_tid < 0) {
		return -10;
	}
	if (rpc_bind(&rpc_main) < 0 || rpc_bind(&rpc_feed) < 0) {
		return -11;
	}
	int r = rpc_call(&rpc_main, A_INIT, 64, 64);
	if (r != 0) {
		return -12;
	}
	rpc_main.buf[0] = rate;
	rpc_main.buf[1] = 16;
	rpc_main.buf[2] = 2;
	r = rpc_call(&rpc_main, A_SET_FORMAT, 12, 4);
	if (r != 0) {
		return -13;
	}
	rpc_main.buf[0] = 0;
	rpc_call(&rpc_main, A_INIT_ADPCM, 4, 4);
	return 0;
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

int ps2go_aud_adpcm_init(void) {
	rpc_main.buf[0] = 0;
	return rpc_call(&rpc_main, A_INIT_ADPCM, 4, 4);
}

// Uploads a blob (16-byte APCM header + blocks) to SPU RAM under id.
int ps2go_aud_load(int id, const void *data, int size) {
	void *iop = SifAllocIopHeap(size);
	if (iop == 0) {
		return -20;
	}
	SifDmaTransfer_t d;
	d.src = (void *)data;
	d.dest = iop;
	d.size = size;
	d.attr = 0;
	int t, tries = 0;
	FlushCache(0);
	while ((t = SifSetDma(&d, 1)) == 0) {
		if (++tries > 100000) {
			SifFreeIopHeap(iop);
			return -21;
		}
	}
	while (SifDmaStat(t) >= 0) {
	}
	rpc_main.buf[0] = (unsigned int)iop;
	rpc_main.buf[1] = size;
	rpc_main.buf[2] = id;
	int r = rpc_call(&rpc_main, A_LOAD_ADPCM, 12, 16);
	SifFreeIopHeap(iop);
	return r;
}

int ps2go_aud_free(int id) {
	rpc_main.buf[0] = id;
	return rpc_call(&rpc_main, A_FREE_ADPCM, 4, 4);
}

int ps2go_aud_voice_vol(int ch, int l, int r) {
	rpc_main.buf[0] = ch;
	rpc_main.buf[1] = l;
	rpc_main.buf[2] = r;
	return rpc_call(&rpc_main, A_SET_ADPCM_VOL, 12, 4);
}

// Starts sample id on voice ch (0..23, or -1 for any free one); the voice
// number, or a negative error.
int ps2go_aud_play(int ch, int id) {
	rpc_main.buf[0] = ch;
	rpc_main.buf[1] = id;
	return rpc_call(&rpc_main, A_PLAY_ADPCM, 8, 4);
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
