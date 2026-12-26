package bootpath

import "testing"

func TestDir(t *testing.T) {
	for _, c := range []struct{ p, dev, dir string }{
		{"mass:RO/RO.ELF", "mass:", "mass:RO/"},
		{"mass:/RO/sub/x.elf", "mass:", "mass:/RO/sub/"},
		{"mass:x.elf", "mass:", "mass:"},
		{"cdrom0:\\ROPS_000.01;1", "cdrom0:", "cdrom0:\\"},
		{"cdrom0:ROPS_000.02;1", "cdrom0:", "cdrom0:"},
		{"host:conscheck.elf", "host:", "host:"},
		{"noDevice", "", ""},
	} {
		Set(c.p)
		if d := Device(); d != c.dev {
			t.Errorf("%s: device %q want %q", c.p, d, c.dev)
		}
		if d := Dir(); d != c.dir {
			t.Errorf("%s: dir %q want %q", c.p, d, c.dir)
		}
	}
	Set("")
	if Path() != "" || Dir() != "" {
		t.Error("empty")
	}
}
