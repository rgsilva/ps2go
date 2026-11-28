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

check: $(BUILD)/smoke.elf
	go test ./tls13
	$(PS2TEST) --until 'Smoke start' --timeout 30 $<

run-smoke: $(BUILD)/smoke.elf
	$(PS2TEST) --run $<
