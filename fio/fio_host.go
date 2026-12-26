//go:build !ps2

package fio

import (
	"os"
	"strings"
	"time"
)

// The host backend maps host: and mass: onto the current directory, for tests of the
// pure Go side; there is no disc.

var files = map[int]*os.File{}
var next = 3
var generation int

func sysGeneration() int { return generation }

var t0 = time.Now()

// sysTicks counts at the EE clock rate (294.912 MHz).
func sysTicks() uint32 { return uint32(time.Since(t0).Nanoseconds() * 294912 / 1000000) }

func sysInit() int { return 0 }

func sysOpen(name string) int {
	f, err := os.Open(strings.TrimPrefix(strings.TrimPrefix(name, "host:"), "mass:"))
	if err != nil {
		if os.IsNotExist(err) {
			return -2
		}
		return -5
	}
	next++
	files[next] = f
	return next
}

func sysDir(name string) int {
	st, err := os.Stat(strings.TrimPrefix(name, "host:"))
	switch {
	case os.IsNotExist(err):
		return -2
	case err != nil:
		return -5
	case !st.IsDir():
		return -20
	}
	return 0
}

// sysCreate maps mass: onto the current directory too (WriteFile's
// device).
func sysCreate(name string) int {
	name = strings.TrimPrefix(strings.TrimPrefix(name, "host:"), "mass:")
	if HostWriteFail != 0 {
		return HostWriteFail
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		if os.IsNotExist(err) {
			return -2
		}
		return -5
	}
	next++
	files[next] = f
	return next
}

// HostWriteFail, when not 0, is the error the next creates return; with
// HostWriteLimit >= 0 writes stop with no space after that many bytes.
// Host builds only.
var (
	HostWriteFail  int
	HostWriteLimit = -1
)

func sysWrite(fd int, p []byte) int {
	if HostWriteLimit >= 0 {
		if HostWriteLimit == 0 {
			return 0
		}
		p = p[:min(len(p), HostWriteLimit)]
		HostWriteLimit -= len(p)
	}
	n, err := files[fd].Write(p)
	if err != nil {
		return -5
	}
	return n
}

func sysClose(fd int) int {
	if f := files[fd]; f != nil {
		f.Close()
		delete(files, fd)
		return 0
	}
	return -9
}

func sysRead(fd int, p []byte) int {
	n, _ := files[fd].Read(p)
	return n
}

func sysSeek(fd int, off int64, whence int) int {
	n, err := files[fd].Seek(off, whence)
	if err != nil {
		return -22
	}
	return int(n)
}

// The host does a started read at once; it reports done on the second
// poll, as a disc read finishes some frames later. Tests change that with
// HostReadDelay and HostReadFail.
var hostRead struct {
	res   int
	polls int
	waits int
}

// HostReadDelay is the number of polls a started read reports not done
// (default 1). Host builds only.
var HostReadDelay = 1

// HostReadFail makes the next n started reads fail with an I/O error.
// Host builds only.
var HostReadFail int

// HostWaits counts the times a call waited for a started read (another
// call while one was in flight). Host builds only.
func HostWaits() int { return hostRead.waits }

func sysReadStart(fd int, p []byte) int {
	n, _ := files[fd].Read(p)
	if HostReadFail > 0 {
		HostReadFail--
		n = -5
	}
	hostRead.res, hostRead.polls = n, 0
	return 0
}

func sysReadPoll() (int, bool) {
	hostRead.polls++
	return hostRead.res, hostRead.polls > HostReadDelay
}

func sysReadWait() int {
	hostRead.waits++
	return hostRead.res
}

// A started seek is done on the first poll. HostSeeks counts them.
var hostSeek struct{ res int }

// HostSeeks counts the started seeks. Host builds only.
var HostSeeks int

func sysSeekStart(fd int, off int64) int {
	HostSeeks++
	hostSeek.res = sysSeek(fd, off, 0)
	return 0
}

func sysSeekPoll() (int, bool) { return hostSeek.res, true }

func sysSeekWait() int { return hostSeek.res }
