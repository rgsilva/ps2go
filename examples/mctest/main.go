// mctest writes a file to the memory card in port 1 (mc0:), reads it back,
// replaces it and reads it again: package memcard. An unformatted card (the
// harness's virtual card starts that way) is formatted first.
package main

import (
	"bytes"
	"time"

	"github.com/rgsilva/ps2go/debug"
	_ "github.com/rgsilva/ps2go/harness"
	"github.com/rgsilva/ps2go/memcard"
	"github.com/rgsilva/ps2go/sifrpc"
)

func fail(what string, err error) {
	debug.Printf("MCTEST FAIL %s: %v\n", what, err)
	for {
		time.Sleep(time.Second)
	}
}

func main() {
	debug.Init()
	debug.Printf("MCTEST start\n")
	if _, err := sifrpc.LoadModule("rom0:XSIO2MAN"); err != nil {
		fail("xsio2man", err)
	}
	if err := memcard.Init(); err != nil {
		fail("init", err)
	}
	debug.Printf("MCTEST init ok\n")
	if err := memcard.Probe(0); err == memcard.ErrUnformatted {
		// The harness's virtual card starts unformatted.
		debug.Printf("MCTEST formatting the virtual card\n")
		if err := memcard.Format(0); err != nil {
			fail("format", err)
		}
		if err := memcard.Probe(0); err != nil {
			fail("probe after format", err)
		}
	} else if err != nil {
		fail("probe", err)
	}
	debug.Printf("MCTEST probe ok\n")
	memcard.Mkdir(0, "/MCTEST")
	data := []byte("host=example\nuser=someone\n")
	if err := memcard.WriteFile(0, "/MCTEST/test.txt", data); err != nil {
		fail("write", err)
	}
	got, err := memcard.ReadFile(0, "/MCTEST/test.txt", 256)
	if err != nil || !bytes.Equal(got, data) {
		fail("read back", err)
	}
	data = []byte("second")
	if err := memcard.WriteFile(0, "/MCTEST/test.txt", data); err != nil {
		fail("rewrite", err)
	}
	got, err = memcard.ReadFile(0, "/MCTEST/test.txt", 256)
	if err != nil || !bytes.Equal(got, data) {
		fail("read after rewrite", err)
	}
	if _, err := memcard.ReadFile(0, "/MCTEST/nothing.txt", 16); err == nil {
		fail("missing file", nil)
	}
	debug.Printf("MCTEST PASS\n")
	for {
		time.Sleep(time.Second)
	}
}
