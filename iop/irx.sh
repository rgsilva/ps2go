#!/bin/sh
# Copies the IOP modules that iop.go embeds from the ps2sdk in $PS2DEV.
set -e
: "${PS2DEV:?set PS2DEV to the ps2dev tree}"
cd "$(dirname "$0")"
for f in $(sed -n 's#^[[:space:]]*//go:embed \(.*\.irx\)$#\1#p' iop.go); do
	[ -f "$PS2DEV/ps2sdk/iop/irx/$f" ] || continue # built elsewhere (usbd-hub.irx)
	cp "$PS2DEV/ps2sdk/iop/irx/$f" "$f"
done
