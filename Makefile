# ps2go: Go packages for the PlayStation 2 (TinyGo, ps2sdk, gsKit).
# `make` builds the smoke program; `make check` boots it in PCSX2.

include ps2.mk

BUILD = build
SOURCES := $(shell find . \( -name '*.go' -o -name '*.c' -o -name '*.fnt' \) -not -path './$(BUILD)/*')

.PHONY: all check check-padtest check-nettest check-mctest irx run-smoke
.DELETE_ON_ERROR:

all: $(BUILD)/smoke.elf

irx: $(PS2GO_IRX)

$(BUILD)/smoke.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/smoke)

$(BUILD)/padtest.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/padtest)

$(BUILD)/mctest.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/mctest)

# memcard: write, read back and replace a file on the card in port 1
# (PCSX2's Mcd001.ps2).
check-mctest: $(BUILD)/mctest.elf
	$(PS2TEST) --until 'MCTEST PASS' --timeout 60 $<

$(BUILD)/fiotest.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/fiotest)

# 1 MiB of the pattern fiotest checks.
$(BUILD)/fiotest.dat: Makefile
	@mkdir -p $(BUILD)
	$(Q)$(PYTHON) -c 'import sys; sys.stdout.buffer.write(bytes((i*7+(i>>8))&255 for i in range(1<<20)))' > $@

$(BUILD)/fiotest.iso: $(BUILD)/fiotest.elf $(BUILD)/fiotest.dat
	$(MKISO) -x $(BUILD)/fiotest.dat $@ $<

$(BUILD)/nettest.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/nettest)

# ps2net.Conn against the harness's echo server (emulated ethernet); not part
# of `check`, which runs without the network.
check-nettest: $(BUILD)/nettest.elf
	$(PS2TEST) --net --until 'NETTEST PASS' --timeout 60 $<

# Sticks held with the harness's keyboard bindings: default mode reports 128,
# analog mode 0 (left, up) or 255 (right, down) and ~128 on release.
check-padtest: $(BUILD)/padtest.elf tests/padtest.steps
	$(PS2TEST) --timeout 90 --log $(BUILD)/padtest.log --visual tests/padtest.steps $<
	@l=$(BUILD)/padtest.log; rest='LX=12[78] LY=12[78] RX=12[78] RY=12[78]'; \
	  grep -q "PADTEST default LX=128 LY=128 RX=128 RY=128" $$l && \
	  grep -q "PADTEST analog LX=0 LY=12[78] RX=12[78] RY=12[78]" $$l && \
	  grep -q "PADTEST analog LX=255 LY=12[78] RX=12[78] RY=12[78]" $$l && \
	  grep -q "PADTEST analog LX=12[78] LY=0 RX=12[78] RY=12[78]" $$l && \
	  grep -q "PADTEST analog LX=12[78] LY=255 RX=12[78] RY=12[78]" $$l && \
	  grep -q "PADTEST analog LX=12[78] LY=12[78] RX=0 RY=12[78]" $$l && \
	  grep -q "PADTEST analog LX=12[78] LY=12[78] RX=255 RY=12[78]" $$l && \
	  grep -q "PADTEST analog LX=12[78] LY=12[78] RX=12[78] RY=0" $$l && \
	  grep -q "PADTEST analog LX=12[78] LY=12[78] RX=12[78] RY=255" $$l && \
	  grep -q "PADTEST analog $$rest" $$l && echo "check padtest: ok" \
	  || { echo "check padtest: FAIL"; grep PADTEST $$l; exit 1; }

check: $(BUILD)/smoke.elf $(BUILD)/fiotest.elf $(BUILD)/fiotest.dat $(BUILD)/fiotest.iso check-padtest check-mctest
	go test ./tls13 ./fio
	$(PS2TEST) --until 'Smoke start' --timeout 30 $<
	$(PS2TEST) --until 'FIOTEST PASS' --timeout 60 $(BUILD)/fiotest.elf
	$(PS2TEST) --until 'FIOTEST PASS' --timeout 60 --elf $(BUILD)/fiotest.elf $(BUILD)/fiotest.iso

run-smoke: $(BUILD)/smoke.elf
	$(PS2TEST) --run $<
