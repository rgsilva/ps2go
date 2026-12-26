// Package usbmass makes a USB drive readable as mass: after an IOP reset:
// Load puts the USB mass storage modules from the ELF onto the IOP, Ready
// waits until a drive answers. Files are then read with package fio
// ("mass:RO/maps.dat"). The file system is FAT12/16/32 (FatFs); exFAT and
// NTFS drives are not read.
package usbmass

import (
	"errors"
	"fmt"
	"time"

	"github.com/rgsilva/ps2go/fio"
	"github.com/rgsilva/ps2go/iop"
	"github.com/rgsilva/ps2go/sifrpc"
)

// Modules is the load order.
var Modules = [...]struct {
	Name string
	Data *[]byte
}{
	{"iomanX", &iop.IomanX},
	{"bdm", &iop.Bdm},
	{"bdmfs_fatfs", &iop.BdmfsFatfs},
	{"usbd", &iop.Usbd},
	{"usbmass_bd", &iop.UsbmassBd},
}

// Load loads the modules in order, after the IOP reset (and after the
// network modules when there are some). report, when given, gets each
// module's name and load result; Load stops at the first failure.
func Load(report func(name string, err error)) error {
	for _, m := range Modules {
		_, err := sifrpc.LoadModuleBuffer(*m.Data)
		if err != nil {
			err = fmt.Errorf("usbmass: %s: %w", m.Name, err)
		}
		if report != nil {
			report(m.Name, err)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ErrNoDrive is Ready's error when no drive answered in time.
var ErrNoDrive = errors.New("usbmass: no USB drive answered")

// root is the drive's root directory: it opens once a drive is mounted.
const root = "mass:/"

// Ready waits until a drive answers on mass: or timeout passes. It tries
// every 100 ms; idle, when given, runs in between (a frame), else it sleeps.
func Ready(timeout time.Duration, idle func()) error {
	deadline := time.Now().Add(timeout)
	for {
		if fio.Dir(root) == nil {
			return nil
		}
		now := time.Now()
		if now.After(deadline) {
			return ErrNoDrive
		}
		for next := now.Add(100 * time.Millisecond); time.Now().Before(next); {
			if idle != nil {
				idle()
			} else {
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
}
