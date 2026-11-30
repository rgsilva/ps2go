#!/usr/bin/env python3
"""Check a video480p run: usage videocheck.py LOG SHOTDIR

For each mode the program entered (V480 enter ... lines in the PCSX2 log) the
CRTC line PCSX2 logged just before it must match the mode (signal,
progressive or interlaced, FIELD or FRAME), the program's marker must give the
frame buffer size and ~59.94 vsyncs per second with no dropped frame, and the
screenshot SHOTDIR/video480p-<mode>.png must have the expected size with the
1-pixel border exactly on its four edges.
"""
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import visual  # noqa: E402

# mode: (CRTC regex, frame buffer w, h, screenshot w, h)
MODES = {
    "480i-field": (r"NTSC 640x448 @ 59\.9\d+ .*Interlaced \(FIELD\)", 640, 448, 640, 448),
    "480i-frame": (r"NTSC 640x448 @ 59\.9\d+ .*Interlaced \(FRAME\)", 640, 224, 640, 448),
    "480p": (r"SDTV +720x480 @ 59\.9\d* Progressive \(FRAME\)", 640, 480, 640, 480),
    "448p": (r"SDTV +720x480 @ 59\.9\d* Progressive \(FRAME\)", 640, 448, 640, 448),
}

errors = []


def fail(msg):
    errors.append(msg)
    print("FAIL " + msg)


def ok(msg):
    print("ok   " + msg)


def kv(line):
    return dict(re.findall(r"(\w+)=(\S+)", line))


def border(path, w, h):
    """The border is on the four edges and nothing white sits just inside."""
    pw, ph, rows = visual.read_png(path)
    if (pw, ph) != (w, h):
        return f"size {pw}x{ph}, expected {w}x{h}"
    # CT16 keeps 5 bits a channel: 255 reads back as 248
    white = (248, 248, 248)
    if any(p != white for p in rows[0]) or any(p != white for p in rows[h - 1]):
        return "top or bottom row is not all white"
    if any(r[0] != white or r[w - 1] != white for r in rows):
        return "left or right column is not all white"
    # inside the border: dark card background, and the corner markers
    if rows[3][100] == white or rows[h // 2 + 3][3] == white or rows[h // 2 + 3][w - 4] == white:
        return "white just inside the border"
    if rows[10][10] != (248, 48, 48) or rows[10][w - 11] != (48, 248, 48) \
            or rows[h - 11][10] != (64, 96, 248) or rows[h - 11][w - 11] != (248, 224, 48):
        return "corner markers missing or moved"
    return None


def main():
    log, shots = sys.argv[1], sys.argv[2]
    lines = [re.sub(r"^\[\s*[\d.]+\]\s*", "", l.rstrip("\n")) for l in open(log, errors="replace")]
    crtc = ""
    pending = None
    seen = set()
    for l in lines:
        if "Set GS CRTC configuration" in l:
            crtc = l
        elif l.startswith("V480 enter "):
            d = kv(l)
            pending = (d["mode"], crtc, d)
        elif l.startswith("V480 mode=") and pending:
            d = kv(l)
            name = d["mode"]
            if name not in MODES:
                fail(f"unknown mode {name}")
                continue
            rx, fw, fh, sw, sh = MODES[name]
            if name not in seen:
                seen.add(name)
                if re.search(rx, pending[1]):
                    ok(f"{name}: PCSX2 CRTC: {pending[1].split('configuration. ')[-1]}")
                else:
                    fail(f"{name}: PCSX2 CRTC line {pending[1]!r} does not match {rx}")
                if (int(d["w"]), int(d["h"])) == (fw, fh):
                    ok(f"{name}: frame buffer {fw}x{fh} interlace={d['interlace']} field={d['field']}")
                else:
                    fail(f"{name}: frame buffer {d['w']}x{d['h']}, expected {fw}x{fh}")
                vps, fps = float(d["vps"]), float(d["fps"])
                if 59.5 <= vps <= 60.5 and d["vsyncs"] == d["frames"] and 59.5 <= fps <= 60.5:
                    ok(f"{name}: {d['vps']} vsyncs/s, {d['fps']} frames/s, {d['vsyncs']} vsyncs = {d['frames']} frames")
                else:
                    fail(f"{name}: vsyncs/s {d['vps']} frames/s {d['fps']} ({d['vsyncs']} vsyncs, {d['frames']} frames)")
                shot = os.path.join(shots, f"video480p-{name}.png")
                err = border(shot, sw, sh) if os.path.exists(shot) else "no screenshot"
                if err:
                    fail(f"{name}: {shot}: {err}")
                else:
                    ok(f"{name}: {shot} {sw}x{sh}, border on the four edges")
    for name in MODES:
        if name not in seen:
            fail(f"{name}: never entered")
    for marker in ("V480 start ", "V480 keep mode=480p", "V480 revert from=480p to=480i-field"):
        if not any(l.startswith(marker) for l in lines):
            fail(f"missing marker {marker!r}")
    ok_back = [i for i, l in enumerate(lines) if l.startswith("V480 enter mode=480p")]
    if ok_back and any(l.startswith("V480 enter mode=480i-field") for l in lines[ok_back[-1]:]):
        ok("Circle went back to 480i-field")
    else:
        fail("Circle did not go back")
    print("check video480p: " + ("FAIL" if errors else "ok"))
    sys.exit(1 if errors else 0)


main()
