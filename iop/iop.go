// Package iop holds the IOP modules (IRX) the programs load, embedded at
// compile time. They are copied from the ps2sdk in $PS2DEV by go generate
// (untracked) and are 16-byte aligned because the SIF reads them by DMA.
package iop

//go:generate sh irx.sh

import _ "embed"

var (
	// Controller support: the SIO2 driver and the pad driver.

	//go:align 16
	//go:embed freesio2.irx
	Freesio2 []byte
	//go:align 16
	//go:embed freepad.irx
	Freepad []byte

	// Networking, in load order: the DEV9 (expansion bay) driver, the
	// network manager, the ethernet driver, and the TCP/IP stack with its
	// netman glue and its EE-side socket RPC server.

	//go:align 16
	//go:embed ps2dev9.irx
	Ps2dev9 []byte
	//go:align 16
	//go:embed netman.irx
	Netman []byte
	//go:align 16
	//go:embed smap.irx
	Smap []byte
	//go:align 16
	//go:embed ps2ip-nm.irx
	Ps2ipNm []byte
	//go:align 16
	//go:embed ps2ip.irx
	Ps2ip []byte
	//go:align 16
	//go:embed ps2ips.irx
	Ps2ips []byte

	// Sound, in load order: the SPU2 driver (the open source libsd) and the
	// audio server on top of it (needs the ROM's cdvdman, which every IOP
	// reset leaves loaded).

	//go:align 16
	//go:embed libsd.irx
	Libsd []byte
	//go:align 16
	//go:embed audsrv.irx
	Audsrv []byte
	// libsd's RPC server: uploads to chosen SPU RAM addresses and voice
	// starts for the effect cache.
	//go:align 16
	//go:embed sdrdrv.irx
	Sdrdrv []byte

	// USB mass storage (package usbmass), in load order: the extended I/O
	// manager (it hooks the ROM's ioman, so the legacy file service sees
	// the new device), the block device manager, its FAT file system
	// ("mass:"), the USB host driver and the USB mass storage block driver.

	//go:align 16
	//go:embed iomanX.irx
	IomanX []byte
	//go:align 16
	//go:embed bdm.irx
	Bdm []byte
	//go:align 16
	//go:embed bdmfs_fatfs.irx
	BdmfsFatfs []byte
	//go:align 16
	//go:embed usbd.irx
	Usbd []byte
	//go:align 16
	//go:embed usbmass_bd.irx
	UsbmassBd []byte
)
