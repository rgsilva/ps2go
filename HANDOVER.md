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

## Not done

- No GitHub repository, nothing pushed. One local commit.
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
