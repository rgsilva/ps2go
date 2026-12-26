// fiotest checks package fio on the console: reads at odd offsets and sizes
// into unaligned buffers (with guard bytes around them), the Seek/Read
// interplay, errors, and that a file opened before an IOP reset is refused
// while a new one works afterwards. The file is build/fiotest.dat (see the
// Makefile), read from host: or, with a disc image, from cdrom0:. With the
// file fiotest.mass next to the ELF (host:) it is read from a USB drive
// (mass:, package usbmass; PCSX2's USB mass storage device), with checks
// of started reads, two open files and name case.
package main

import (
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/rgsilva/ps2go/debug"
	"github.com/rgsilva/ps2go/fio"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/sifrpc"
)

const fileSize = 1 << 20

var failed int

func pat(i int) byte { return byte(i*7 + i>>8) }

func check(ok bool, what string) {
	if !ok {
		failed++
		debug.Printf("FAIL %s\n", what)
	}
}

// readCheck reads n bytes at off into a buffer that starts mis bytes after
// a 64-byte boundary and compares them with the pattern and the guards.
func readCheck(f *fio.File, buf []byte, mis, n int, off int64) bool {
	for i := range buf {
		buf[i] = 0xAA
	}
	p := buf[mis+16 : mis+16+n]
	got, err := f.ReadAt(p, off)
	want := n
	if rest := fileSize - int(off); rest < n {
		want = rest
	}
	if got != want || (want < n) != (err == io.EOF) || (want == n && err != nil) {
		debug.Printf("readAt off=%d n=%d mis=%d: got %d err %v\n", off, n, mis, got, err)
		return false
	}
	for i := 0; i < got; i++ {
		if p[i] != pat(int(off)+i) {
			debug.Printf("readAt off=%d n=%d mis=%d: byte %d is %#x want %#x\n", off, n, mis, i, p[i], pat(int(off)+i))
			return false
		}
	}
	for i := 0; i < mis+16; i++ {
		if buf[i] != 0xAA {
			debug.Printf("readAt off=%d n=%d mis=%d: guard before %d hit\n", off, n, mis, i)
			return false
		}
	}
	for i := mis + 16 + got; i < len(buf); i++ {
		if buf[i] != 0xAA {
			debug.Printf("readAt off=%d n=%d mis=%d: guard after %d hit\n", off, n, mis, i)
			return false
		}
	}
	return true
}

func main() {
	debug.Init()
	if err := sifrpc.ResetAndPatchIOP(); err != nil {
		debug.Printf("reset: %v\n", err)
		return
	}
	dir := "host:"
	if probe, err := fio.Open("cdrom0:FIOTEST.DAT"); err == nil {
		probe.Close()
		dir = "cdrom0:"
	}
	mass := false
	if probe, err := fio.Open("host:fiotest.mass"); err == nil {
		probe.Close()
		mass, dir = true, "mass:"
		if !massUp() {
			debug.Printf("FIOTEST FAIL usb\n")
			return
		}
	}
	path := dir + "fiotest.dat"
	debug.Printf("fiotest on %s\n", path)

	f, err := fio.Open(path)
	if err != nil {
		debug.Printf("open: %v\n", err)
		failed++
		return
	}
	check(f.Size() == fileSize, "size")

	buf := make([]byte, 4096+256)
	offs := []int64{0, 1, 2, 3, 15, 16, 17, 63, 64, 65, 511, 512, 513, 2047, 2048, 2049, 4095, 4097, 65535, 65537, fileSize - 4097, fileSize - 65, fileSize - 17, fileSize - 1}
	sizes := []int{1, 2, 3, 7, 15, 16, 17, 31, 63, 64, 65, 127, 129, 1000, 2047, 2048, 2049, 4000}
	miss := []int{0, 1, 3, 4, 8, 13, 16, 31, 33, 63}
	if dir != "host:" {
		// Every disc read costs emulated seek time: a smaller grid.
		offs = []int64{0, 1, 17, 2049, 65537, fileSize - 17}
		sizes = []int{1, 15, 17, 65, 2049}
		miss = []int{0, 1, 13, 33}
	}
	bad, cases := 0, 0
	for _, off := range offs {
		for _, n := range sizes {
			for _, mis := range miss {
				cases++
				if !readCheck(f, buf, mis, n, off) {
					bad++
				}
			}
		}
	}
	debug.Printf("readAt cases %d, bad %d\n", cases, bad)
	check(bad == 0, "readAt grid")

	// Past the end.
	p := make([]byte, 10)
	n, err := f.ReadAt(p, fileSize)
	check(n == 0 && err == io.EOF, "readAt at end")
	n, err = f.ReadAt(p, fileSize-4)
	check(n == 4 && err == io.EOF, "readAt crossing end")
	_, err = f.ReadAt(p, -1)
	check(err != nil, "negative offset")

	// Seek and Read, with ReadAt in between.
	pos, err := f.Seek(1000, io.SeekStart)
	check(pos == 1000 && err == nil, "seek start")
	n, _ = f.Read(p)
	check(n == 10 && p[0] == pat(1000), "read after seek")
	f.ReadAt(p, 5000)
	n, _ = f.Read(p)
	check(n == 10 && p[0] == pat(1010), "read after readAt keeps offset")
	pos, _ = f.Seek(-5, io.SeekCurrent)
	check(pos == 1015, "seek current")
	pos, _ = f.Seek(-3, io.SeekEnd)
	check(pos == fileSize-3, "seek end")
	n, err = f.Read(p)
	check(n == 3 && p[2] == pat(fileSize-1), "read tail")
	n, err = f.Read(p)
	check(n == 0 && err == io.EOF, "read at end")

	// Whole file in odd pieces into one unaligned buffer.
	big := make([]byte, fileSize+8)
	t0 := time.Now()
	f.Seek(0, io.SeekStart)
	got, err := io.ReadFull(f, big[3:3+fileSize])
	dt := time.Since(t0)
	check(got == fileSize && err == nil, "read whole file")
	ok := true
	for i := 0; i < fileSize; i++ {
		if big[3+i] != pat(i) {
			ok = false
			debug.Printf("whole file: byte %d is %#x\n", i, big[3+i])
			break
		}
	}
	check(ok, "whole file pattern")
	check(big[0] == 0 && big[1] == 0 && big[2] == 0 && big[fileSize+3] == 0, "whole file guards")
	debug.Printf("whole file 1 MiB in %d ms\n", dt.Milliseconds())

	// Errors.
	_, err = fio.Open(dir + "nothere.dat")
	check(errors.Is(err, fs.ErrNotExist), "missing file")
	_, err = fio.Open("usb9:x")
	check(err != nil, "unknown device")

	if mass {
		massChecks(f)
	}

	// An IOP reset invalidates the file; a new Open binds again.
	check(sifrpc.ResetAndPatchIOP() == nil, "second reset")
	if mass {
		check(massUp(), "usb after the second reset")
	}
	_, err = f.ReadAt(p, 0)
	check(errors.Is(err, fio.ErrReset), "read after reset")
	check(f.Close() == nil, "close after reset")
	g, err := fio.Open(path)
	check(err == nil, "open after reset")
	if err == nil {
		n, _ = g.ReadAt(p, 100)
		check(n == 10 && p[0] == pat(100) && p[9] == pat(109), "read after reset")
		check(g.Close() == nil, "close")
		check(g.Close() != nil, "double close")
	}
	if mass {
		massWrites()
	}
	data, err := fio.ReadFile(path)
	check(err == nil && len(data) == fileSize && data[fileSize-1] == pat(fileSize-1), "ReadFile")

	if failed == 0 {
		debug.Printf("FIOTEST PASS\n")
	} else {
		debug.Printf("FIOTEST FAIL %d\n", failed)
	}
	for {
		time.Sleep(time.Second)
	}
}
