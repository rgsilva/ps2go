# HANDOVER

State on 2026-11-28.

## What this is

The shared PS2 packages, taken out of `~/dev/ps2go/tinygo-ps2-demos/lib` so
that more than one project can use them. Module `github.com/rgsilva/ps2go`.
First user: the RO-PS2 client (Ragnarok Online client in TinyGo, proposal
only, own repository to be created). GoKart and the other demos still use
their own copy in the demos repository.

## Done

- Copied from the demos repo at 606448b: `debug dmakit fonts gskit harness
  iop libpad netman ps2ip ps2net rtc sifrpc tls13 vec` (packages at the
  root, no `lib/`), and the tools (`pcsx2/`, `png2raw.py`, `mkiso.py`,
  `mkpixfont.py`, `imageserver.py`, the gcc wrapper). No git history.
- Imports changed from `ps2go/lib/x` to `github.com/rgsilva/ps2go/x`.
- IRX files: untracked, copied from `$PS2DEV` by `iop/irx.sh` (`go generate
  ./iop`, or the `$(PS2GO_IRX)` rule). The list comes from the `go:embed`
  lines in `iop/iop.go`.
- `ps2.mk`: build settings for programs that use the packages.
- `examples/smoke` and `make check`: pass in PCSX2. An outside project with
  a `replace` in its `go.mod` and `ps2.mk` included also builds and boots.

## Added after the copy (not in the demos repo's lib/)

- `fio`: read-only files from `host:` and `cdrom0:` on ps2sdk fileio (no
  extra IRX), rebinding after an IOP reset through `sifrpc.Generation()`.
  `File.StartRead`/`ReadDone` (2026-11-29): one read the file service does
  while the EE goes on (fileio NOWAIT mode only around that request; any
  other fio call first waits for it and keeps its result). ro-ps2 uses it
  for sprite packs and map packs from the disc (no more 42 ms frames).
  `examples/fiotest` checks it from the host filesystem and from a disc
  (`make check`). `mass:` (USB) is not done: one more entry in `devices`
  plus the USB modules.
- `libpad`: stick values (`LX LY RX RY`) and `Pad.SetAnalog()`. Not checked
  with a real stick: the harness only presses buttons.
- Harness: every run enables PCSX2's HostFs (data dir `data-hostfs`); the
  root of `host:` is the ELF's directory.
- Found by M0: `debug.Printf` (libdebug's scr_printf) after gsKit is up
  corrupts the picture and stalls the frame loop; use `debug.Serialf` then.
  `os.Mount` cannot expose `fio` (TinyGo's baremetal `os.OpenFile` builds
  stdio handles only).

- `gsmesh` (2026-11-28, for RO-PS2's tribench): static meshes with all
  vertex work on the EE. Meshes = shared positions + batches (Quads,
  Triangles, Strips) of corners (position index, color, u, v), one texture
  per batch, optional back-face cull. Per mesh: bounding box against the
  view (cull, or per-primitive tests when it crosses the near plane or the
  guard band; such primitives are dropped, not clipped). REGLIST packets
  (24 bytes a vertex; quads carry PRIM in the register list) written
  through the UCAB segment into two alternating buffers, sent by DMA REF
  tags injected into gsKit's queue (`gskit.QueueRef`). Z = near/w * 65535
  (16-bit Z, GEQUAL). Not on real hardware yet.
- `gskit`: `QueueRef`, `WaitDMA`, `WaitFinish`, `GSTexture.TEX0/TEX1`.
- `ticks`: COP0 Count (EE cycles), checked against `time.Now` in PCSX2.

## Not done

- No GitHub repository, nothing pushed. Local commits only.
- The demos repo is unchanged. Moving it to this module (imports, Makefile
  on `ps2.mk`, delete `lib/` except `lib/gokart`) is the next step, when the
  user says so. Until then a fix here must be copied there, or the other way.
- The suite (`tests/suite`, `tests/net`, controls) is still in the demos
  repo; it tests the toolchain and these packages together.
- `tools/pcsx2/visual.py` still starts the imagestream and GoKart servers
  for `--net` (demo-specific helpers).
- No `clean` rule in the Makefile, no LICENSE file (the demos repo has none).
- `go.work` did not work for an outside project while the module is not
  published (Go asked GitHub for the module); `replace` works offline.

## Build on this machine

`export GOENV_VERSION=1.25.10`, `config.mk` (untracked) sets `PS2DEV` and
`TINYGO`. The link needs the `ps2dev/ps2dev:v2.0.0` Docker image (pulled
2026-11-28). See `~/dev/ps2go.md` and `~/dev/ps2go/NOTES.md`.

## Added for RO-PS2 M1 (2026-11-29)

- `gskit`: `UploadCLUT` (palette alone into
  VRAM), `GSTexture.SetPaletteVRAM` and `Alias` (pages share one CLUT, or
  one page drawn with several palettes), `VRAMSize`/`VRAMFree`,
  `FlushDCache`.

## Added for RO-PS2 M2 (2026-11-29)

- `gsmesh`: `Batch.Blend` (PRIM ABE, the ALPHA register's equation);
  `Renderer.Reserve(n)` (no allocation in Draw); box culling by plane
  tests in homogeneous coordinates (`planeCode`) instead of divided
  outcodes, so meshes with corners behind the near plane are culled when
  they are outside a screen edge (before: drawn, on the slow path).
- `gskit`: `GSTexture.SetVRAM(vram, clut)` for callers that manage VRAM
  themselves (upload without allocation); fonts are 8-bit now (index =
  alpha, white palette): 65 KB of VRAM instead of 256 KB, same picture.

## Added for RO-PS2 M3 (2026-11-29)

- `gsmesh`: `ScreenVertex` and `Renderer.Quad` (a textured quad of four
  already projected vertices, per-vertex Z and Q, optional blend, written
  into the frame's packets in order with the meshes); the texture
  registers are written by one helper (`texRegs`) for batches and quads.

## gskit.GSTexture.SetSize (2026-11-29)

`SetSize(w, h)` changes a texture object's size and buffer width (TBW,
128-pixel aligned for T8 as gsKit does), so one object can draw or upload
many pages placed with `SetVRAM` (ro-ps2's `cmd/ro` sprite pages).
