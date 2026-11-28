// Padtest: prints the pad's buttons and sticks on the serial port whenever
// they change, first in the pad's default mode, then (after Start) in
// analog mode (SetAnalog). tests/padtest.steps drives it in PCSX2.
package main

import (
	"time"

	"github.com/rgsilva/ps2go/debug"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/iop"
	"github.com/rgsilva/ps2go/libpad"
	"github.com/rgsilva/ps2go/sifrpc"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func main() {
	debug.Init()
	must(sifrpc.ResetAndPatchIOP())
	_, err := sifrpc.LoadModuleBuffer(iop.Freesio2)
	must(err)
	_, err = sifrpc.LoadModuleBuffer(iop.Freepad)
	must(err)
	must(libpad.Init())
	pad, err := libpad.PortOpen(libpad.PORT_0, libpad.SLOT_0)
	must(err)

	mode := "default"
	var last libpad.ReadResult
	first := true
	debug.Printf("PADTEST ready\n")
	for {
		r, ok := pad.Read()
		if ok {
			if r.Start && !last.Start && mode == "default" {
				if err := pad.SetAnalog(); err != nil {
					debug.Printf("PADTEST analog FAIL: %v\n", err)
				} else {
					mode = "analog"
					debug.Printf("PADTEST analog mode set\n")
				}
			}
			if first || abs(int(r.LX)-int(last.LX)) > 4 || abs(int(r.LY)-int(last.LY)) > 4 ||
				abs(int(r.RX)-int(last.RX)) > 4 || abs(int(r.RY)-int(last.RY)) > 4 ||
				r.Left != last.Left || r.Right != last.Right || r.Up != last.Up || r.Down != last.Down {
				debug.Printf("PADTEST %s LX=%d LY=%d RX=%d RY=%d dpad=%s%s%s%s\n", mode, r.LX, r.LY, r.RX, r.RY,
					flag(r.Up, "U"), flag(r.Down, "D"), flag(r.Left, "L"), flag(r.Right, "R"))
			}
			last, first = r, false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func flag(b bool, s string) string {
	if b {
		return s
	}
	return "-"
}
