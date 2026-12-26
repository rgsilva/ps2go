// Package bootpath tells where the program was started from: argv[0] as
// the loader passed it ("mass:RO/RO.ELF" from uLaunchELF on a USB drive,
// "cdrom0:\SLUS_000.00;1" from a disc, "host:x.elf" from ps2link or
// PCSX2), its device and its folder. Importing it replaces libcglue's
// argv hook, so the libc working directory is not set.
package bootpath

import "strings"

var override string

// Set replaces argv[0] (tests that act as if started from another place).
func Set(path string) { override = path }

// Path is argv[0], "" when the loader gave none.
func Path() string {
	if override != "" {
		return override
	}
	return sysArg0()
}

// Device is the device of Path with its colon ("mass:", "cdrom0:",
// "host:"), "" when there is none.
func Device() string {
	p := Path()
	if i := strings.IndexByte(p, ':'); i > 0 {
		return p[:i+1]
	}
	return ""
}

// Dir is the folder of Path with its device and a trailing separator
// ("mass:RO/", "cdrom0:\", "host:"), "" when Path has no device.
func Dir() string {
	p := Path()
	i := strings.IndexByte(p, ':')
	if i <= 0 {
		return ""
	}
	if j := strings.LastIndexAny(p, "/\\"); j > i {
		return p[:j+1]
	}
	return p[:i+1]
}
