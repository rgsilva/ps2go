// Nettest: checks ps2net.Dial/Conn against the harness's echo server
// (host.ps2go:17777, run with --net): a read that finds nothing returns a
// timeout at once and without allocating, a large write goes out whole and
// comes back intact. Prints NETTEST lines on the serial port.
package main

import (
	"net"
	"runtime"
	"time"

	"github.com/rgsilva/ps2go/debug"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/netman"
	"github.com/rgsilva/ps2go/ps2ip"
	"github.com/rgsilva/ps2go/ps2net"
	"github.com/rgsilva/ps2go/ticks"
)

func fail(msg string) {
	debug.Serialf("NETTEST FAIL %s\n", msg)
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
	c, err := ps2net.Dial("host.ps2go:17777")
	if err != nil {
		fail("dial: " + err.Error())
	}
	debug.Serialf("NETTEST dial ok\n")

	// Idle reads: timeout error, quick, no allocation.
	buf := make([]byte, 64)
	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	t0 := ticks.Now()
	const n = 200
	for i := 0; i < n; i++ {
		c.SetReadDeadline(time.Now().Add(time.Microsecond))
		k, err := c.Read(buf)
		te, ok := err.(interface{ Timeout() bool })
		if k != 0 || !ok || !te.Timeout() {
			fail("idle read: " + errStr(err))
		}
	}
	us := ticks.Micros(uint64(ticks.Now()-t0)) / n
	runtime.ReadMemStats(&ms1)
	debug.Serialf("NETTEST idle read %d us, %d mallocs per 200\n", us, ms1.Mallocs-ms0.Mallocs)
	if ms1.Mallocs != ms0.Mallocs {
		fail("idle reads allocate")
	}
	if us > 2000 {
		fail("idle read is slow")
	}

	// A write of several RPC chunks echoes back whole.
	msg := make([]byte, 5000)
	for i := range msg {
		msg[i] = byte(i*7 + i>>8)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if k, err := c.Write(msg); k != len(msg) || err != nil {
		fail("write: " + errStr(err))
	}
	got := make([]byte, 0, len(msg))
	rd := make([]byte, 1500)
	for len(got) < len(msg) {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		k, err := c.Read(rd)
		if err != nil {
			fail("echo read: " + errStr(err))
		}
		got = append(got, rd[:k]...)
	}
	for i := range msg {
		if got[i] != msg[i] {
			fail("echo differs")
		}
	}
	// For comparison: the net package's TCPConn on the same idle read.
	if sc, err := net.Dial("tcp", "host.ps2go:17777"); err == nil {
		runtime.ReadMemStats(&ms0)
		t0 = ticks.Now()
		for i := 0; i < 20; i++ {
			sc.SetReadDeadline(time.Now().Add(time.Microsecond))
			sc.Read(buf)
		}
		us = ticks.Micros(uint64(ticks.Now()-t0)) / 20
		runtime.ReadMemStats(&ms1)
		debug.Serialf("NETTEST net.TCPConn idle read %d us, %d mallocs per 20\n", us, ms1.Mallocs-ms0.Mallocs)
		sc.Close()
	}
	c.Close()
	if _, err := c.Read(buf); err == nil {
		fail("read after close")
	}
	debug.Serialf("NETTEST PASS\n")
	for {
		time.Sleep(time.Second)
	}
}

func errStr(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}
