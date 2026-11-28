# ps2go: Go packages for the PlayStation 2 (TinyGo, ps2sdk, gsKit).
# `make` builds the smoke program; `make check` boots it in PCSX2.

include ps2.mk

BUILD = build
SOURCES := $(shell find . \( -name '*.go' -o -name '*.c' -o -name '*.fnt' \) -not -path './$(BUILD)/*')

.PHONY: all check irx run-smoke
.DELETE_ON_ERROR:

all: $(BUILD)/smoke.elf

irx: $(PS2GO_IRX)

$(BUILD)/smoke.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/smoke)

$(BUILD)/fiotest.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/fiotest)

# 1 MiB of the pattern fiotest checks.
$(BUILD)/fiotest.dat: Makefile
	@mkdir -p $(BUILD)
	$(Q)$(PYTHON) -c 'import sys; sys.stdout.buffer.write(bytes((i*7+(i>>8))&255 for i in range(1<<20)))' > $@

$(BUILD)/fiotest.iso: $(BUILD)/fiotest.elf $(BUILD)/fiotest.dat
	$(MKISO) -x $(BUILD)/fiotest.dat $@ $<

check: $(BUILD)/smoke.elf $(BUILD)/fiotest.elf $(BUILD)/fiotest.dat $(BUILD)/fiotest.iso
	go test ./tls13 ./fio
	$(PS2TEST) --until 'Smoke start' --timeout 30 $<
	$(PS2TEST) --until 'FIOTEST PASS' --timeout 60 $(BUILD)/fiotest.elf
	$(PS2TEST) --until 'FIOTEST PASS' --timeout 60 --elf $(BUILD)/fiotest.elf $(BUILD)/fiotest.iso

run-smoke: $(BUILD)/smoke.elf
	$(PS2TEST) --run $<
