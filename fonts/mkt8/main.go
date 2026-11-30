// Command mkt8 converts a FNT font to a T8 font file (fonts.T8):
// go run ./fonts/mkt8 in.fnt out.t8
package main

import (
	"fmt"
	"os"

	"github.com/rgsilva/ps2go/fonts"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: mkt8 in.fnt out.t8")
		os.Exit(2)
	}
	b, err := os.ReadFile(os.Args[1])
	if err == nil {
		b, err = fonts.T8(b)
	}
	if err == nil {
		err = os.WriteFile(os.Args[2], b, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
