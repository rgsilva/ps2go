# ps2go: Go packages for the PlayStation 2 (TinyGo, ps2sdk, gsKit).
# `make` builds the smoke program; `make check` boots it in PCSX2.

include ps2.mk

BUILD = build
SOURCES := $(shell find . \( -name '*.go' -o -name '*.c' -o -name '*.fnt' \) -not -path './$(BUILD)/*')

.PHONY: all check check-fiotest-mass check-padtest check-nettest check-netburst check-mctest check-audio irx-update run-smoke audiotest-data \
	video480p iso-video480p check-video480p
.DELETE_ON_ERROR:

all: $(BUILD)/smoke.elf

# Copies the embedded IOP modules again from $(PS2DEV); update iop/SDK with it.
irx-update:
	$(Q)PS2DEV=$(PS2DEV) sh iop/irx.sh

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

$(BUILD)/audiotest.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/audiotest)

# Tones and loops for audiotest, next to the ELF (host: is its directory).
audiotest-data: $(BUILD)/mus_a.mus
$(BUILD)/mus_a.mus: tools/mkaudiotest/main.go audio/snd/*.go
	$(Q)go run ./tools/mkaudiotest $(BUILD)

$(BUILD)/audiotest.iso: $(BUILD)/audiotest.elf $(BUILD)/mus_a.mus
	$(MKISO) -x $(BUILD)/sfx.snd -x $(BUILD)/mus_a.mus -x $(BUILD)/mus_b.mus $@ $<

# audio: SPU2 output recorded by PCSX2 (video capture with audio) while
# audiotest runs, then analysed (tones, pan, volume, loop seam, crossfade,
# stall, fade out). Own instance: PINE slot 28012 + 10 x PS2GO_LANE unless
# AUDIO_SLOT is set (a lane's runs need their own data directory and cards).
AUDIO_SLOT ?= $(shell echo $$((28012 + 10 * $${PS2GO_LANE:-0})))
check-audio: $(BUILD)/audiotest.elf $(BUILD)/audiotest.iso tests/audiotest.steps tools/pcsx2/audiocheck.py
	@(ulimit -v 4000000 && go test -timeout 120s ./audio/...) && \
	  $(PS2TEST) --pine-slot $(AUDIO_SLOT) --timeout 90 --log $(BUILD)/audiotest.log --visual tests/audiotest.steps --capture $(BUILD)/audiotest $< && \
	  grep -aq 'AUDIOTEST PASS' $(BUILD)/audiotest.log && \
	  ! grep -a 'AUDIOTEST FAIL' $(BUILD)/audiotest.log && \
	  $(PYTHON) tools/pcsx2/audiocheck.py --profile audiotest $(BUILD)/audiotest.wav && \
	  $(PS2TEST) --pine-slot $(AUDIO_SLOT) --timeout 120 --log $(BUILD)/audiotest-iso.log --visual tests/audiotest.steps --capture $(BUILD)/audiotest-iso --elf $< $(BUILD)/audiotest.iso && \
	  grep -aq 'AUDIOTEST source cdrom0:' $(BUILD)/audiotest-iso.log && grep -aq 'AUDIOTEST PASS' $(BUILD)/audiotest-iso.log && \
	  $(PYTHON) tools/pcsx2/audiocheck.py --profile audiotest $(BUILD)/audiotest-iso.wav && \
	  grep -a 'AUDIOTEST \(stall\|stats\|voices\)' $(BUILD)/audiotest.log | sed 's/^\[ *[0-9.]*\] //' && echo "check audio: ok" \
	  || { echo "check audio: FAIL"; exit 1; }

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

$(BUILD)/netburst.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/netburst)

# ps2net under bursts from examples/netburst/host (port 17790) while the PS2
# reads late or slowly; needs the emulated ethernet, not part of `check`.
check-netburst: $(BUILD)/netburst.elf
	@cd examples/netburst/host && go build -o $(abspath $(BUILD))/netburst-host .
	@$(BUILD)/netburst-host & h=$$!; trap "kill $$h" EXIT; \
	  $(PS2TEST) --net --no-net-helpers --until 'NETBURST PASS' --timeout 150 $<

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

# fiotest on a USB drive: PCSX2's USB mass storage device on a 64 MB FAT32
# image (mkfs.vfat, mtools) with fiotest.dat at the root and in sub/; the
# marker fiotest.mass next to the ELF selects mass:.
USB_IMAGE = $(BUILD)/mass/usb.img
PS2TEST_USB = --ini USB1.Type=Msd --ini USB1.Msd_ImagePathMsd=$(abspath $(USB_IMAGE))
$(USB_IMAGE): $(BUILD)/fiotest.dat
	@mkdir -p $(dir $@)
	$(Q)rm -f $@.new && truncate -s 64M $@.new && mkfs.vfat -F 32 -n FIOTEST $@.new > /dev/null && \
	  mmd -i $@.new ::sub && mcopy -i $@.new $< ::fiotest.dat && mcopy -i $@.new $< ::sub/fiotest.dat && mv $@.new $@

check-fiotest-mass: $(BUILD)/fiotest.elf $(USB_IMAGE)
	$(Q)ln -f $< $(BUILD)/mass/fiotest.elf && touch $(BUILD)/mass/fiotest.mass
	$(PS2TEST) --until 'FIOTEST PASS' --timeout 60 $(PS2TEST_USB) $(BUILD)/mass/fiotest.elf
	$(Q)[ "$$(mtype -i $(USB_IMAGE) ::wtest.txt)" = "$$(printf 'fiotest write\nkey=value')" ] && \
	  mdir -i $(USB_IMAGE) ::sub/w.bin | grep -q ' 100 ' && echo "check fiotest-mass: the host reads the written files" \
	  || { echo "check fiotest-mass: FAIL (written files on the image)"; exit 1; }

check: $(BUILD)/smoke.elf $(BUILD)/fiotest.elf $(BUILD)/fiotest.dat $(BUILD)/fiotest.iso check-padtest check-mctest check-audio check-fiotest-mass
	# Host tests under a memory and time cap: a leaking test fails the check
	# instead of taking the machine down.
	ulimit -v 4000000 && go test -timeout 120s ./tls13 ./fio ./bootpath ./audio/... ./fonts
	python3 -I tools/mkiso_test.py
	$(PS2TEST) --until 'Smoke start' --timeout 30 $<
	$(PS2TEST) --until 'FIOTEST PASS' --timeout 60 $(BUILD)/fiotest.elf
	$(PS2TEST) --until 'FIOTEST PASS' --timeout 60 --elf $(BUILD)/fiotest.elf $(BUILD)/fiotest.iso

run-smoke: $(BUILD)/smoke.elf
	$(PS2TEST) --run $<

# video480p: a test card that switches between 480i and 480p while running
# (examples/video480p); `make iso-video480p` writes the disc image and the
# instructions text for the console.
video480p: $(BUILD)/video480p.elf
iso-video480p: $(BUILD)/video480p.iso $(BUILD)/video480p.txt

$(BUILD)/video480p.elf: $(SOURCES) $(PS2GO_IRX) Makefile ps2.mk
	$(call ps2go_build,$@,./examples/video480p)

$(BUILD)/video480p.iso: $(BUILD)/video480p.elf
	$(MKISO) -v VIDEO480P $@ $<

$(BUILD)/video480p.txt: tests/video480p.txt
	@mkdir -p $(BUILD)
	cp $< $@

# Every mode by pad in PCSX2 (steps file), screenshots build/video480p-<mode>.png,
# then the log, CRTC lines and screenshots checked; then the disc boots.
check-video480p: $(BUILD)/video480p.elf $(BUILD)/video480p.iso tests/video480p.steps tools/pcsx2/videocheck.py
	$(PS2TEST) --timeout 150 --log $(BUILD)/video480p.log --visual tests/video480p.steps $<
	$(PYTHON) tools/pcsx2/videocheck.py $(BUILD)/video480p.log $(BUILD)
	$(PS2TEST) --until 'V480 mode=480i-field' --timeout 60 --elf $< $(BUILD)/video480p.iso
