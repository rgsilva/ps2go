//go:build !ps2

package fio

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadAndSeek(t *testing.T) {
	data := make([]byte, 5000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	path := filepath.Join(t.TempDir(), "f.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Size() != 5000 {
		t.Fatalf("size %d", f.Size())
	}
	p := make([]byte, 77)
	if n, err := f.ReadAt(p, 4990); n != 10 || err != io.EOF || !bytes.Equal(p[:n], data[4990:]) {
		t.Fatalf("ReadAt tail: %d %v", n, err)
	}
	if n, err := f.ReadAt(p, 123); n != 77 || err != nil || !bytes.Equal(p, data[123:200]) {
		t.Fatalf("ReadAt: %d %v", n, err)
	}
	if _, err := f.Seek(-10, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	if n, err := f.Read(p); n != 10 || err != nil {
		t.Fatalf("Read: %d %v", n, err)
	}
	if n, err := f.Read(p); n != 0 || err != io.EOF {
		t.Fatalf("Read at end: %d %v", n, err)
	}
	all, err := ReadFile("host:" + path)
	if err != nil || !bytes.Equal(all, data) {
		t.Fatalf("ReadFile: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(p); err == nil {
		t.Fatal("read after close")
	}
	if _, err := Open("host:" + path + ".missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	if _, err := Open("foo:x"); err == nil {
		t.Fatal("unknown device")
	}
}

func TestCdromPath(t *testing.T) {
	if got := cdromPath("data/map.bin"); got != "cdrom0:\\DATA\\MAP.BIN;1" {
		t.Fatal(got)
	}
}

func TestStartRead(t *testing.T) {
	data := make([]byte, 3000)
	for i := range data {
		data[i] = byte(i * 13)
	}
	path := filepath.Join(t.TempDir(), "a.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.ReadDone(); err == nil {
		t.Fatal("ReadDone without a read")
	}
	p := make([]byte, 1000)
	if err := f.StartRead(p, 2500); err == nil {
		t.Fatal("read past the end started")
	}
	if err := f.StartRead(p, 1000); err != nil {
		t.Fatal(err)
	}
	if err := f.StartRead(p, 0); err == nil {
		t.Fatal("second read started")
	}
	polls := 0
	for spin := 0; ; spin++ {
		if spin > 1000 {
			t.Fatal("read never finished")
		}
		done, err := f.ReadDone()
		polls++
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	if polls != 2 || !bytes.Equal(p, data[1000:2000]) {
		t.Fatalf("polls %d, data differs", polls)
	}
	// A blocking call waits for a started read and keeps its result.
	if err := f.StartRead(p, 2000); err != nil {
		t.Fatal(err)
	}
	q := make([]byte, 10)
	if n, err := f.ReadAt(q, 5); n != 10 || err != nil || !bytes.Equal(q, data[5:15]) {
		t.Fatalf("ReadAt during a started read: %d %v", n, err)
	}
	if done, err := f.ReadDone(); !done || err != nil || !bytes.Equal(p, data[2000:3000]) {
		t.Fatalf("settled read: %v %v", done, err)
	}
}

// Busy never waits; a read it finds done is kept for ReadDone and a second
// file can start at once without waiting. The destination stays referenced
// until collected.
func TestBusy(t *testing.T) {
	data := make([]byte, 4096)
	for i := range data {
		data[i] = byte(i * 5)
	}
	dir := t.TempDir()
	pa, pb := filepath.Join(dir, "a.bin"), filepath.Join(dir, "b.bin")
	os.WriteFile(pa, data, 0o644)
	os.WriteFile(pb, data, 0o644)
	a, err := Open("host:" + pa)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open("host:" + pb)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	defer func(d int) { HostReadDelay = d }(HostReadDelay)
	HostReadDelay = 3
	if Busy() {
		t.Fatal("busy with no read")
	}
	p, q := make([]byte, 100), make([]byte, 100)
	if err := a.StartRead(p, 0); err != nil {
		t.Fatal(err)
	}
	if a.abuf == nil {
		t.Fatal("destination not kept")
	}
	w0 := HostWaits()
	n := 0
	for Busy() {
		if n++; n > 1000 {
			t.Fatal("busy for ever")
		}
	}
	if n != 3 || HostWaits() != w0 {
		t.Fatalf("busy polls %d, waits %d", n, HostWaits()-w0)
	}
	if err := b.StartRead(q, 100); err != nil {
		t.Fatal(err)
	}
	if HostWaits() != w0 {
		t.Fatal("second StartRead waited")
	}
	if done, err := a.ReadDone(); !done || err != nil || !bytes.Equal(p, data[:100]) || a.abuf != nil {
		t.Fatalf("collect after Busy: %v %v", done, err)
	}
	// While b's read is in flight, a's StartRead is refused, not waited for.
	if err := a.StartRead(p, 0); !errors.Is(err, ErrBusy) || HostWaits() != w0 {
		t.Fatalf("StartRead during another read: %v, waits %d", err, HostWaits()-w0)
	}
	for spin := 0; ; spin++ {
		if spin > 1000 {
			t.Fatal("read never finished")
		}
		if done, err := b.ReadDone(); done {
			if err != nil || !bytes.Equal(q, data[100:200]) {
				t.Fatal(err)
			}
			break
		}
	}
	HostReadFail = 1
	if err := a.StartRead(p, 0); err != nil {
		t.Fatal(err)
	}
	for spin := 0; ; spin++ {
		if spin > 1000 {
			t.Fatal("read never finished")
		}
		if done, err := a.ReadDone(); done {
			if err == nil {
				t.Fatal("failed read reported fine")
			}
			break
		}
	}
}

// A StartRead away from the file service's offset starts the seek and
// returns; the read follows on a poll. SeekWait seeks at once. A call that
// waits finishes both. Timed counts the calls.
func TestStartedSeek(t *testing.T) {
	data := make([]byte, 8192)
	for i := range data {
		data[i] = byte(i * 11)
	}
	path := filepath.Join(t.TempDir(), "s.bin")
	os.WriteFile(path, data, 0o644)
	f, err := Open("host:" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	Timed = true
	defer func() { Timed = false }()
	Stat = Stats{}
	p := make([]byte, 100)
	s0 := HostSeeks
	if err := f.StartRead(p, 4000); err != nil || f.astate != readSeek || HostSeeks != s0+1 {
		t.Fatalf("started seek: %v state %d", err, f.astate)
	}
	if !Busy() {
		t.Fatal("not busy during the seek")
	}
	for spin := 0; ; spin++ {
		if spin > 100 {
			t.Fatal("never done")
		}
		if done, err := f.ReadDone(); done {
			if err != nil || !bytes.Equal(p, data[4000:4100]) {
				t.Fatalf("read after the seek: %v", err)
			}
			break
		}
	}
	if Stat.SeekStart.N != 1 || Stat.Start.N != 1 || Stat.Walk != 4000 || Stat.Seek.N != 0 {
		t.Fatalf("stats %+v", Stat)
	}
	// The next piece follows on: no seek.
	if err := f.StartRead(p, 4100); err != nil || f.astate != readBusy || HostSeeks != s0+1 {
		t.Fatalf("follow-on read: %v state %d", err, f.astate)
	}
	q := make([]byte, 10)
	if _, err := f.ReadAt(q, 0); err != nil || !bytes.Equal(q, data[:10]) {
		t.Fatal(err)
	}
	if done, err := f.ReadDone(); !done || err != nil || !bytes.Equal(p, data[4100:4200]) {
		t.Fatalf("settled: %v", err)
	}
	// A blocking call during a started seek: the seek, then the read.
	if err := f.StartRead(p, 6000); err != nil || f.astate != readSeek {
		t.Fatal(err)
	}
	if _, err := f.ReadAt(q, 20); err != nil || !bytes.Equal(q, data[20:30]) {
		t.Fatal(err)
	}
	if done, err := f.ReadDone(); !done || err != nil || !bytes.Equal(p, data[6000:6100]) {
		t.Fatalf("settled seek: %v", err)
	}
	if Stat.Wait.N < 2 {
		t.Fatalf("waits %d", Stat.Wait.N)
	}
	SeekWait = true
	defer func() { SeekWait = false }()
	if err := f.StartRead(p, 100); err != nil || f.astate != readBusy || HostSeeks != s0+2 || Stat.Seek.N == 0 {
		t.Fatalf("SeekWait: %v state %d seeks %d", err, f.astate, HostSeeks-s0)
	}
	for {
		if done, err := f.ReadDone(); done {
			if err != nil || !bytes.Equal(p, data[100:200]) {
				t.Fatal(err)
			}
			break
		}
	}
}

func TestWriteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.txt")
	long := bytes.Repeat([]byte("0123456789"), 10000) // over writeChunk
	if err := WriteFile("mass:"+path, long); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFile("mass:" + path); err != nil || !bytes.Equal(got, long) {
		t.Fatalf("read back: %d bytes, %v", len(got), err)
	}
	short := []byte("fb=24\n")
	if err := WriteFile("mass:"+path, short); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, short) {
		t.Fatalf("not cut: %q", got[:min(len(got), 20)])
	}
	if err := WriteFile("mass:"+path, nil); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Size() != 0 {
		t.Fatalf("empty write: %d", st.Size())
	}
	for _, p := range []string{"host:" + path, "cdrom0:X.TXT"} {
		if err := WriteFile(p, short); !errors.Is(err, ErrReadOnly) || Writable(p) {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if !Writable("mass:RO/roclient.txt") {
		t.Fatal("mass: not writable")
	}
	if err := WriteFile("foo:x", short); err == nil {
		t.Fatal("unknown device")
	}
	HostWriteLimit = 3
	err := WriteFile("mass:"+path, short)
	HostWriteLimit = -1
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Fatalf("full drive: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "fb=" {
		t.Fatalf("part written: %q", got)
	}
	HostWriteFail = -13
	err = WriteFile("mass:"+path, short)
	HostWriteFail = 0
	if !errors.Is(err, Errno(-13)) {
		t.Fatalf("create fail: %v", err)
	}
}
