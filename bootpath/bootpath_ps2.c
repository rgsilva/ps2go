//go:build ps2

// argv[0] as the loader gave it. crt0 hands argc/argv to this hook before
// main; it replaces libcglue's weak one, which sets the working directory
// (unused: every path names its device).
#include <string.h>

static char arg0[256];

void _libcglue_args_parse(int argc, char **argv) {
	if (argc < 1 || argv[0] == NULL) {
		return;
	}
	strncpy(arg0, argv[0], sizeof(arg0) - 1);
}

const char *ps2go_bootpath_arg0(void) { return arg0; }
