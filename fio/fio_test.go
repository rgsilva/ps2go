//go:build !ps2

package fio

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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
	for {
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
