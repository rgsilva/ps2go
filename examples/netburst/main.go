// Netburst: receives bursts from examples/netburst/host (host.ps2go:17790,
// run with --net) while reading late or slowly, and checks every byte
// arrives. Modes, one connection each:
//   - P reads through Conn.Pump every 16 ms (40000 bytes in 100-byte writes);
//   - S sleeps 3 s first, then reads like P;
//   - B is S with one large write from the host;
//   - L reads at most one 960-byte Read per 16 ms, no read buffer;
//   - T is L with 100000 bytes sent faster than L reads, and a 6-byte
//     TryWrite each 16 ms;
//   - Q is T read through Pump.
//
// P, B, L and Q must get every byte. S and T lose the connection in PCSX2:
// the IOP stack keeps 32 receive buffers (one per segment, PBUF_POOL_SIZE),
// drops the 33rd unread segment, and PCSX2's NAT never retransmits.
// Prints NETBURST lines on the serial port.
package main

import (
	"time"

	"github.com/rgsilva/ps2go/debug"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/netman"
	"github.com/rgsilva/ps2go/ps2ip"
	"github.com/rgsilva/ps2go/ps2net"
	"github.com/rgsilva/ps2go/ticks"
)

var want = 40000

var ring [64 << 10]byte

func fail(msg string) {
	debug.Serialf("NETBURST FAIL %s\n", msg)
	for {
		time.Sleep(time.Second)
	}
}

func main() {
	debug.Init()
	if err := ps2net.Load(); err != nil {
		fail("load: " + err.Error())
	}
	netman.WaitLink(3 * time.Second)
	if err := ps2ip.SetDHCP(10 * time.Second); err != nil {
		fail("dhcp: " + err.Error())
	}
	ps2net.Use()
	modes := "PSBLTQ"
	ok := true
	for i := 0; i < len(modes); i++ {
		m := modes[i]
		if !run(m) && m != 'S' && m != 'T' {
			ok = false
		}
	}
	if ok {
		debug.Serialf("NETBURST PASS\n")
	} else {
		debug.Serialf("NETBURST FAIL some mode lost data\n")
	}
	for {
		time.Sleep(time.Second)
	}
}

func run(mode byte) bool {
	var c *ps2net.Conn
	var err error
	d0 := ticks.Now()
	for tries := 0; ; tries++ {
		c, err = ps2net.Dial("host.ps2go:17790")
		if err == nil {
			break
		}
		if tries == 0 {
			debug.Serialf("NETBURST mode=%c dial: %s (retrying)\n", mode, err.Error())
		}
		if ticks.Micros(uint64(ticks.Now()-d0)) > 120000000 {
			fail("dial: " + err.Error())
		}
		time.Sleep(time.Second)
	}
	if ms := ticks.Micros(uint64(ticks.Now()-d0)) / 1000; ms > 1000 {
		debug.Serialf("NETBURST mode=%c dial took %d ms\n", mode, ms)
	}
	if _, err := c.Write([]byte{mode}); err != nil {
		fail("write: " + err.Error())
	}
	if mode != 'L' && mode != 'T' {
		c.UseReadBuffer(ring[:])
	}
	if mode == 'S' || mode == 'B' {
		time.Sleep(3 * time.Second)
	}
	buf := make([]byte, 960)
	want = 40000
	if mode == 'T' || mode == 'Q' {
		want = 100000
	}
	got, bad := 0, 0
	var callMax, peak, readMax, writeMax uint64
	tick := []byte{1, 2, 3, 4, 5, 6}
	t0 := ticks.Now()
	last := t0
	for got < want {
		now := ticks.Now()
		if ticks.Micros(uint64(now-last)) > 5000000 {
			break
		}
		t := ticks.Now()
		if mode == 'T' || mode == 'Q' {
			tw := ticks.Now()
			c.TryWrite(tick)
			writeMax = max(writeMax, ticks.Micros(uint64(ticks.Now()-tw)))
		}
		if mode != 'L' && mode != 'T' {
			c.Pump(0)
			peak = max(peak, uint64(c.Buffered()))
		}
		for {
			c.SetReadDeadline(time.Now().Add(-time.Second))
			tr := ticks.Now()
			k, err := c.Read(buf)
			readMax = max(readMax, ticks.Micros(uint64(ticks.Now()-tr)))
			for j := 0; j < k; j++ {
				if buf[j] != byte((got+j)%251) {
					bad++
				}
			}
			got += k
			if k > 0 {
				last = ticks.Now()
			}
			if err != nil || k == 0 || mode == 'L' || mode == 'T' {
				if err != nil && !isTimeout(err) {
					debug.Serialf("NETBURST mode=%c read error %s\n", mode, err.Error())
					got = -got
				}
				break
			}
		}
		callMax = max(callMax, ticks.Micros(uint64(ticks.Now()-t)))
		if got < 0 {
			got = -got
			break
		}
		time.Sleep(16 * time.Millisecond)
	}
	ms := ticks.Micros(uint64(ticks.Now()-t0)) / 1000
	debug.Serialf("NETBURST mode=%c got=%d want=%d bad=%d ms=%d frame_max_us=%d read_max_us=%d write_max_us=%d buffered_max=%d\n",
		mode, got, want, bad, ms, callMax, readMax, writeMax, peak)
	c.Close()
	return got == want && bad == 0
}

func isTimeout(err error) bool {
	t, ok := err.(interface{ Timeout() bool })
	return ok && t.Timeout()
}
