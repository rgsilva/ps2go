package main

import (
	"errors"
	"io/fs"
	"time"
	"unsafe"

	"github.com/rgsilva/ps2go/debug"
	"github.com/rgsilva/ps2go/fio"
	"github.com/rgsilva/ps2go/usbmass"
)

// massUp loads the USB modules and waits for the drive.
func massUp() bool {
	t := time.Now()
	err := usbmass.Load(func(name string, err error) {
		debug.Printf("usb module %s: %v\n", name, err)
	})
	if err != nil {
		return false
	}
	debug.Printf("usb modules in %d ms\n", time.Since(t).Milliseconds())
	t = time.Now()
	if err := usbmass.Ready(15*time.Second, nil); err != nil {
		debug.Printf("usb ready: %v\n", err)
		return false
	}
	debug.Printf("usb drive ready in %d ms\n", time.Since(t).Milliseconds())
	return true
}

// massChecks: folders, name case, started reads, two files at once.
func massChecks(f *fio.File) {
	check(fio.Dir("mass:/") == nil, "root dir")
	check(fio.Dir("mass:sub") == nil, "sub dir")
	check(fio.Dir("mass:/sub/") == nil, "sub dir with slashes")
	err := fio.Dir("mass:nodir")
	check(errors.Is(err, fs.ErrNotExist), "missing dir")
	debug.Printf("missing dir: %v\n", err)
	_, err = fio.Open("mass:sub/nothere.dat")
	check(errors.Is(err, fs.ErrNotExist), "missing file in sub")
	debug.Printf("missing file: %v\n", err)

	up, err := fio.Open("mass:FIOTEST.DAT")
	check(err == nil, "upper-case name")
	g, err := fio.Open("mass:sub/fiotest.dat")
	check(err == nil, "file in sub")
	if up == nil || g == nil {
		return
	}
	defer up.Close()
	defer g.Close()

	// Started reads on two files, interleaved with plain reads of a third.
	buf := make([]byte, 64<<10+64)
	a := buf[64-int(uintptrOf(buf)%64):][:32<<10]
	b := make([]byte, 1000)
	bad := 0
	t := time.Now()
	polls := 0
	for i := 0; i < 32; i++ {
		off := int64(i) * 31 * 1024
		src := up
		if i%2 == 1 {
			src = g
		}
		if err := src.StartRead(a, off); err != nil {
			debug.Printf("startread %d: %v\n", i, err)
			bad++
			continue
		}
		for {
			done, err := src.ReadDone()
			if done {
				if err != nil {
					debug.Printf("readdone %d: %v\n", i, err)
					bad++
				}
				break
			}
			polls++
		}
		for k := range a {
			if a[k] != pat(int(off)+k) {
				bad++
				debug.Printf("started read %d: byte %d\n", i, k)
				break
			}
		}
		if n, err := f.ReadAt(b, off+7); n != len(b) || err != nil || b[0] != pat(int(off)+7) {
			bad++
			debug.Printf("plain read %d: %d %v\n", i, n, err)
		}
	}
	debug.Printf("started reads 32 x 32 KB in %d ms, %d polls not done\n", time.Since(t).Milliseconds(), polls)
	check(bad == 0, "started reads")
}

func uintptrOf(b []byte) uintptr { return uintptr(unsafe.Pointer(&b[0])) }
