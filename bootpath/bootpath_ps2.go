//go:build ps2

package bootpath

/*
const char *ps2go_bootpath_arg0(void);
*/
import "C"

func sysArg0() string { return C.GoString(C.ps2go_bootpath_arg0()) }
