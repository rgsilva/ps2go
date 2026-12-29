# Build settings for programs that use these packages. A program's Makefile
# includes this file:
#
#   PS2GO ?= ../ps2go
#   include $(PS2GO)/ps2.mk
#
#   build/game.elf: $(PS2GO_IRX) ...
#   	$(call ps2go_build,$@,./cmd/game)
#
# Local settings go in config.mk next to the including Makefile, or on the
# command line:
#   PS2DEV     ps2dev tree: headers, libraries and IOP modules
#   TINYGO     the tinygo-ps2 binary
#   IMAGE      docker image with the ps2sdk gcc (unless one is on PATH)
#   PCSX2_DIR  PCSX2 install for the harness (tools/pcsx2/setup-pcsx2.sh)

PS2GO := $(patsubst %/,%,$(dir $(abspath $(lastword $(MAKEFILE_LIST)))))

-include config.mk

PS2DEV    ?= /usr/local/ps2dev
TINYGO    ?= tinygo
IMAGE     ?= ps2dev/ps2dev:v2.0.0
PCSX2_DIR ?= $(HOME)/dev/ps2go/tools/pcsx2
PYTHON    ?= python3
V         ?= 0
Q = $(if $(filter 1,$(V)),,@)

# Bytes of libc heap after the program (gsKit structures, C mallocs); the Go
# heap is the rest of the RAM up to the stack.
LIBC_HEAP ?= 4*1024*1024

TINYGO_FLAGS = -gc precise -opt 2 -target ps2 $(if $(filter 1,$(V)),-x)
# The directory with the gcc wrapper for PATH. In Go's module cache the
# files are not executable: there tools/gccdir.sh writes a small script in
# the temp directory that runs the wrapper with sh.
PS2GO_TOOLS := $(abspath $(PS2GO)/tools)
PS2GO_BIN := $(shell sh $(PS2GO_TOOLS)/gccdir.sh)
TINYGO_ENV = PS2DEV=$(PS2DEV) PS2DEV_IMAGE=$(IMAGE) PATH=$(PS2GO_BIN):$$PATH \
             PS2GO_TOOLS=$(PS2GO_TOOLS) PS2GO_GCC_WRAP=$(PS2GO_BIN) \
             TINYGOROOT=$$($(TINYGO) env TINYGOROOT) \
             PS2GO_HARNESS=$(PS2GO)/tools/pcsx2 PS2GO_PCSX2_DIR=$(PCSX2_DIR)

# $(call ps2go_build,out.elf,./package[,extra tinygo flags[,libc heap]])
define ps2go_build
	@echo "  TINYGO  $(1)"
	$(Q)mkdir -p $(dir $(1))
	$(Q)$(TINYGO_ENV) $(TINYGO) build $(TINYGO_FLAGS) $(3) \
	  -ldflags '-extldflags "-Wl,--defsym=_heap_size=$(or $(4),$(LIBC_HEAP))"' -o $(1) $(2)
endef

# IOP modules the iop package embeds (in the repository; `make irx-update`
# in ps2go copies them again from $(PS2DEV)).
PS2GO_IRX = $(wildcard $(PS2GO)/iop/*.irx)

# The PCSX2 harness: $(PS2TEST) [--until 'text'] [--net] [--visual x.steps] x.elf
TIMEOUT ?= 120
PS2TEST = PS2GO_PCSX2_DIR=$(PCSX2_DIR) $(PYTHON) $(PS2GO)/tools/pcsx2/ps2test.py --timeout $(TIMEOUT)
PNG2RAW = $(PYTHON) $(PS2GO)/tools/png2raw.py
MKISO   = $(PYTHON) $(PS2GO)/tools/mkiso.py
