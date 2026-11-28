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
