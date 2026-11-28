// Package ticks reads the EE's cycle counter (COP0 Count): a cheap timer
// for profiling. It wraps every 14.5 s; differences of uint32 values are
// correct across one wrap.
package ticks

/*
static unsigned int ps2go_ticks(void) {
	unsigned int c;
	__asm__ __volatile__("mfc0 %0, $9" : "=r"(c));
	return c;
}
*/
import "C"

// Hz is the counter's rate, the EE clock.
const Hz = 294912000

// Now returns the cycle counter.
func Now() uint32 { return uint32(C.ps2go_ticks()) }

// Micros converts a number of cycles to microseconds.
func Micros(cycles uint64) uint64 { return cycles * 1000 / (Hz / 1000) }
