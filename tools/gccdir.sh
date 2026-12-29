#!/bin/sh
# Prints the directory to put on PATH for mips64r5900el-ps2-elf-gcc: this
# one when the wrapper here is executable, else a directory under the temp
# directory with a script that runs the wrapper with sh ($PS2GO_TOOLS).
set -e
self=$(cd "$(dirname "$0")" && pwd)
gcc=mips64r5900el-ps2-elf-gcc
if [ -x "$self/$gcc" ]; then
	echo "$self"
	exit 0
fi
dir="${TMPDIR:-/tmp}/ps2go-bin-$(id -u)"
mkdir -p "$dir"
new="$dir/$gcc.$$"
printf '%s\n' '#!/bin/sh' "exec sh \"\$PS2GO_TOOLS/$gcc\" \"\$@\"" > "$new"
chmod +x "$new"
mv "$new" "$dir/$gcc"
echo "$dir"
