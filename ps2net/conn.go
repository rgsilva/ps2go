package ps2net

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"time"
	"unsafe"

	"tinygo.org/x/drivers/netdev"
)

// Conn is a TCP connection made by Dial, for programs that poll the socket
// once a frame. It implements net.Conn. Unlike the net package's TCPConn:
//   - Read with a deadline that has already passed (or passes during the
//     first check) costs one select and returns the shared timeout error:
//     no sleep, no allocation;
//   - Write sends everything or returns an error (no short writes);
//   - TryWrite never waits (a frame loop keeps the unsent bytes);
//   - with UseReadBuffer, Pump moves what the IOP holds into an EE-side
//     buffer that Read serves first.
type Conn struct {
	fd     int
	rd, wr time.Time
	closed bool
	up     bool // DialStart: the connection is made
	rb    []byte // EE-side receive ring, nil without one
	rh, rn int    // ring head and byte count
	rerr   error  // error met by Pump, returned when the ring is empty
}

type addrString string

func (a addrString) Network() string { return "tcp" }
func (a addrString) String() string  { return string(a) }

var errClosed = errors.New("ps2net: connection closed")

// Dial connects to "host:port" (a name is resolved through the stack's DNS
// server). The connect call itself blocks the program until the IOP's stack
// answers.
func Dial(addr string) (*Conn, error) {
	host, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(ps, 10, 16)
	if err != nil {
		return nil, netdev.ErrMalAddr
	}
	d := &Driver{}
	ip, err := d.GetHostByName(host)
	if err != nil {
		return nil, err
	}
	fd, err := d.Socket(netdev.AF_INET, netdev.SOCK_STREAM, netdev.IPPROTO_TCP)
	if err != nil {
		return nil, err
	}
	if err := d.Connect(fd, host, netip.AddrPortFrom(ip, uint16(port))); err != nil {
		d.Close(fd)
		return nil, err
	}
	d.SetSockOpt(fd, 6, 1, 1) // TCP_NODELAY
	return &Conn{fd: fd}, nil
}

// DialStart begins a connection to "host:port" without waiting for it (a
// name is still resolved first): poll Connected, give up with Close. The
// socket stays non-blocking, which the Conn's calls do not mind.
func DialStart(addr string) (*Conn, error) {
	host, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(ps, 10, 16)
	if err != nil {
		return nil, netdev.ErrMalAddr
	}
	d := &Driver{}
	ip, err := d.GetHostByName(host)
	if err != nil {
		return nil, err
	}
	fd, err := d.Socket(netdev.AF_INET, netdev.SOCK_STREAM, netdev.IPPROTO_TCP)
	if err != nil {
		return nil, err
	}
	ret := cconnectStart(fd, uint32(toC(ip)), uint32(port))
	if ret < 0 {
		d.Close(fd)
		return nil, cerr("connect", ret)
	}
	d.SetSockOpt(fd, 6, 1, 1) // TCP_NODELAY
	return &Conn{fd: fd, up: ret > 0}, nil
}

// Connected reports whether the connection DialStart began is up, and its
// error once it failed. It does not wait.
func (c *Conn) Connected() (bool, error) {
	if c.closed {
		return false, errClosed
	}
	if c.up {
		return true, nil
	}
	ret := cready(c.fd, 1)
	if ret < 0 {
		return false, cerr("connect", ret)
	}
	if ret == 0 {
		return false, nil
	}
	if e := csockerr(c.fd); e < 0 {
		return false, cerr("connect", e)
	}
	c.up = true
	return true, nil
}

// waitFor polls until the socket is ready (want 0 read, 1 write). With a
// deadline it sleeps at most until the deadline between checks.
func waitFor(fd, want int, deadline time.Time) error {
	for {
		ret := cready(fd, want)
		if ret < 0 {
			return cerr("select", ret)
		}
		if ret > 0 {
			return nil
		}
		sleep := pollInterval
		if !deadline.IsZero() {
			left := time.Until(deadline)
			if left <= 0 {
				return netdev.ErrTimeout
			}
			if left < sleep {
				sleep = left
			}
		}
		time.Sleep(sleep)
	}
}

// Read reads what is available; with a deadline set it returns a timeout
// error (Timeout() true) when nothing arrived in time.
func (c *Conn) Read(b []byte) (int, error) {
	if c.closed {
		return 0, errClosed
	}
	if len(b) == 0 {
		return 0, nil
	}
	if c.rb != nil {
		return c.readRing(b)
	}
	if err := waitFor(c.fd, 0, c.rd); err != nil {
		return 0, err
	}
	n := crecv(c.fd, unsafe.Pointer(&b[0]), len(b))
	if n < 0 {
		return 0, cerr("recv", cint(n))
	}
	if n == 0 {
		return 0, ioEOF
	}
	return n, nil
}

// rpcChunk is the most one recv RPC returns (ps2net.c RPC_CHUNK).
const rpcChunk = 960

// UseReadBuffer gives the connection an EE-side receive buffer (nil: none).
// The caller keeps b and gives it to one open connection at a time.
func (c *Conn) UseReadBuffer(b []byte) {
	c.rb, c.rh, c.rn = b, 0, 0
}

// Buffered returns the bytes waiting in the read buffer.
func (c *Conn) Buffered() int { return c.rn }

// Pump moves the data the IOP's stack holds for the socket into the read
// buffer: a select and a recv of up to 960 bytes per step, until the
// socket is empty, the buffer is full or max bytes moved (max <= 0: no
// limit). It returns the bytes moved; an error is kept for Read.
func (c *Conn) Pump(max int) int {
	if c.closed || c.rb == nil || c.rerr != nil {
		return 0
	}
	moved := 0
	for c.rn < len(c.rb) && (max <= 0 || moved < max) {
		ret := cready(c.fd, 0)
		if ret < 0 {
			c.rerr = cerr("select", ret)
			break
		}
		if ret == 0 {
			break
		}
		t := c.rh + c.rn
		if t >= len(c.rb) {
			t -= len(c.rb)
		}
		room := min(len(c.rb)-c.rn, len(c.rb)-t, rpcChunk)
		n := crecv(c.fd, unsafe.Pointer(&c.rb[t]), room)
		if n < 0 {
			c.rerr = cerr("recv", cint(n))
			break
		}
		if n == 0 {
			c.rerr = ioEOF
			break
		}
		c.rn += n
		moved += n
		if n < room {
			break
		}
	}
	return moved
}

// readRing is Read with a read buffer.
func (c *Conn) readRing(b []byte) (int, error) {
	if c.rn == 0 && c.rerr == nil {
		c.Pump(0)
		if c.rn == 0 && c.rerr == nil {
			if err := waitFor(c.fd, 0, c.rd); err != nil {
				return 0, err
			}
			c.Pump(0)
		}
	}
	if c.rn == 0 {
		if c.rerr != nil {
			return 0, c.rerr
		}
		return 0, netdev.ErrTimeout
	}
	n := 0
	for n < len(b) && c.rn > 0 {
		k := copy(b[n:], c.rb[c.rh:min(len(c.rb), c.rh+c.rn)])
		n += k
		c.rn -= k
		c.rh += k
		if c.rh == len(c.rb) {
			c.rh = 0
		}
	}
	if c.rn == 0 {
		c.rh = 0
	}
	return n, nil
}

// Write sends all of b or returns the error with the count sent.
func (c *Conn) Write(b []byte) (int, error) {
	if c.closed {
		return 0, errClosed
	}
	done := 0
	for done < len(b) {
		if err := waitFor(c.fd, 1, c.wr); err != nil {
			return done, err
		}
		n := csend(c.fd, unsafe.Pointer(&b[done]), len(b)-done)
		if n < 0 {
			return done, cerr("send", cint(n))
		}
		if n == 0 {
			if !c.wr.IsZero() && !time.Now().Before(c.wr) {
				return done, netdev.ErrTimeout
			}
			time.Sleep(pollInterval)
		}
		done += n
	}
	return done, nil
}

// tryChunk is the most TryWrite hands to the stack in one call.
const tryChunk = 1024

// TryWrite sends what the socket takes now, without waiting: one select,
// then at most 1 KB. It returns 0 and no error when the socket cannot take
// data; the caller keeps the rest and tries again later.
func (c *Conn) TryWrite(b []byte) (int, error) {
	if c.closed {
		return 0, errClosed
	}
	if len(b) == 0 {
		return 0, nil
	}
	ret := cready(c.fd, 1)
	if ret < 0 {
		return 0, cerr("select", ret)
	}
	if ret == 0 {
		return 0, nil
	}
	n := min(len(b), tryChunk)
	s := csend(c.fd, unsafe.Pointer(&b[0]), n)
	if s < 0 {
		return 0, cerr("send", cint(s))
	}
	return s, nil
}

// Close closes the socket.
func (c *Conn) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	return (&Driver{}).Close(c.fd)
}

func (c *Conn) LocalAddr() net.Addr                { return addrString("ps2") }
func (c *Conn) RemoteAddr() net.Addr               { return addrString("remote") }
func (c *Conn) SetDeadline(t time.Time) error      { c.rd, c.wr = t, t; return nil }
func (c *Conn) SetReadDeadline(t time.Time) error  { c.rd = t; return nil }
func (c *Conn) SetWriteDeadline(t time.Time) error { c.wr = t; return nil }
