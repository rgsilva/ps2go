package fonts

import (
	"bytes"
	"testing"
)

// The embedded T8 atlas is the conversion of ui12.fnt (go run ./fonts/mkt8
// fonts/ui12.fnt fonts/ui12.t8 after a change of the FNT).
func TestUI12T8Current(t *testing.T) {
	b, err := T8(UI12)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, UI12T8) {
		t.Fatal("fonts/ui12.t8 is stale: run go run ./fonts/mkt8 fonts/ui12.fnt fonts/ui12.t8")
	}
	if len(UI12T8) != T8Header+256*256 {
		t.Fatalf("size %d", len(UI12T8))
	}
}
