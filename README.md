# ps2go

Go packages for the PlayStation 2, for programs built with the
[tinygo-ps2](https://github.com/rgsilva/tinygo-ps2) fork (`-target ps2`) and
linked against the ps2sdk and gsKit.

Needs Go 1.26 (tested with 1.26.3) and the fork's TinyGo 0.46 or newer.

## Packages

| Package | What it does |
|---|---|
| `gskit` | graphics: screen, textures (CT32, CT16, T8 with palettes), sprites, fonts, 3D triangle lists |
| `dmakit` | DMA setup, needed before gsKit |
| `libpad` | controllers |
| `sifrpc` | IOP reset and module loading |
| `iop` | the IOP modules (IRX), embedded |
| `fio` | files on `host:`, `cdrom0:` and `mass:` (read; whole-file write on `mass:`) |
| `usbmass` | USB drive as `mass:` (FAT12/16/32), behind a hub too |
| `bootpath` | where the program was started from (argv[0]: device and folder) |
| `audio` | sound through audsrv: ADPCM effects in SPU RAM and a PCM stream |
| `memcard` | whole files on the memory card in port 1 (`mc0:`): write, read, mkdir, format; ROM modules XMCMAN and XMCSERV |
| `debug` | text on the screen and on the serial port |
| `rtc` | wall clock from the console's RTC |
| `netman`, `ps2ip`, `ps2net` | ethernet, TCP/IP, and the driver behind Go's `net` package |
| `tls13` | TLS 1.3 client; `ps2net.EnableTLS()` wires it into `net` (`net.DialTLS`, https in `net/http`); without that call a program carries no TLS code (about 1 MB) |
| `fonts` | FNT fonts |
| `vec` | `float32` vectors and matrices |
| `gsmesh` | static 3D meshes: textured, Gouraud-shaded, Z-buffered |
| `gsreg` | GS register values (blend, dither, sprite texel coordinates) |
| `gsvideo` | video mode helpers: vsync counter, GS register writes in the draw queue |
| `ticks` | the EE cycle counter, for profiling |
| `harness` | guest side of the PCSX2 test harness |

## Tools

- `tools/pcsx2/`: the headless PCSX2 harness (`ps2test.py`: run, wait for a
  marker, screenshots, visual comparison, emulated network). With `--net` it also
  starts the command line in `PS2GO_NET_SERVER`, a program's own server.
- `tools/png2raw.py`: PNG to raw GS textures.
- `tools/mkiso.py`: bootable disc images.
- `tools/mkpixfont.py`: builds `fonts/pixel.fnt`.
- `tools/mips64r5900el-ps2-elf-gcc`: runs the ps2sdk gcc from the ps2dev
  Docker image when there is no native one on `PATH`.

## Using it from another project

Require a tagged version in `go.mod`:

```
require github.com/rgsilva/ps2go v0.1.2
```

To work on the library and the program together, point at a local checkout
instead, with a `replace` line or a `go.work` file beside the program:

```
replace github.com/rgsilva/ps2go => ../ps2go
```

and include `ps2.mk` from the project's Makefile:

```make
# a checkout, or the module cache: $(shell go list -m -f '{{.Dir}}' github.com/rgsilva/ps2go)
PS2GO ?= ../ps2go
include $(PS2GO)/ps2.mk

build/game.elf: $(PS2GO_IRX) $(wildcard cmd/game/*.go)
	$(call ps2go_build,$@,./cmd/game)

check: build/game.elf
	$(PS2TEST) --until 'Game start' --timeout 30 $<
```

`ps2.mk` reads `config.mk` from the project's directory (`PS2DEV`, `TINYGO`).
The IOP modules are in the repository (`iop/*.irx`, from the SDK named in
`iop/SDK`), so a program that requires a tagged version of this module builds
with no checkout beside it. The ps2sdk in `$PS2DEV` must be that same SDK:
the modules and the EE libraries talk to each other. `make irx-update`
copies them again from `$PS2DEV`.

## Checking this repository

```
make          # build/smoke.elf (examples/smoke)
make check    # host tests, then the smoke and file programs in PCSX2 (ELF and disc)
```

## License

MIT, see [LICENSE](LICENSE). Some files come from other projects and keep
their own terms:

| File | From | Terms |
|---|---|---|
| `fonts/ui*.fnt`, `fonts/ui12.t8` | bitmaps of Liberation Sans Bold | SIL Open Font License 1.1 |
| `iop/*.irx` | IOP modules of the ps2sdk, unchanged; `usbd-hub.irx` is its `usbd` built with `iop/usbd-hub.patch` | Academic Free License 2.0 (ps2sdk) |
| `tls13/roots.pem` | Mozilla's CA root bundle, as distributed by curl | Mozilla Public License 2.0 |

Programs built with these packages link the ps2sdk and gsKit (Academic Free
License 2.0) and embed ps2sdk IOP modules.
