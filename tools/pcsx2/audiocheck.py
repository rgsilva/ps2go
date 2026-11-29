#!/usr/bin/env python3
"""Checks of the audio PCSX2 recorded (ps2test.py --capture): a 48 kHz stereo
WAV, analysed with the standard library only.

  audiocheck.py [--profile audiotest] FILE.wav     run a profile's checks
  audiocheck.py --report FILE.wav [FREQ...]        timeline of tone levels

The library part (Audio) is what profiles and other checks build on: tone
level per window (Goertzel), dominant frequency, zero-crossing regularity (a
loop seam shows up as an irregular interval), runs of silence.
"""
import argparse
import array
import math
import sys
import wave

DECIM = 4  # analysis rate = file rate / DECIM


class Audio:
    def __init__(self, path):
        w = wave.open(path)
        if w.getsampwidth() != 2:
            raise ValueError("16-bit WAV expected")
        self.rate = w.getframerate()
        ch = w.getnchannels()
        d = array.array("h")
        d.frombytes(w.readframes(w.getnframes()))
        w.close()
        if ch == 1:
            self.ch = [d]
        else:
            self.ch = [d[i::ch] for i in range(ch)]
        self.n = len(self.ch[0])
        self.seconds = self.n / self.rate
        self._dec = {}

    def dec(self, c):
        """Channel c at rate/DECIM (box filter)."""
        if c not in self._dec:
            x = self.ch[c]
            m = len(x) // DECIM
            self._dec[c] = [sum(x[i * DECIM:(i + 1) * DECIM]) / DECIM for i in range(m)]
        return self._dec[c]

    def rms(self, c, t0, t1):
        x = self.ch[c][int(t0 * self.rate):int(t1 * self.rate)]
        return math.sqrt(sum(v * v for v in x) / len(x)) if len(x) else 0.0

    def tone(self, c, freq, t0, t1):
        """RMS level of freq in channel c between t0 and t1 (Goertzel)."""
        r = self.rate / DECIM
        x = self.dec(c)[int(t0 * r):int(t1 * r)]
        n = len(x)
        if n < 8:
            return 0.0
        coef = 2 * math.cos(2 * math.pi * freq / r)
        s1 = s2 = 0.0
        for v in x:
            s0 = v + coef * s1 - s2
            s2, s1 = s1, s0
        p = s1 * s1 + s2 * s2 - coef * s1 * s2
        return math.sqrt(max(p, 0)) * 2 / n * 0.70710678

    def timeline(self, c, freq, win=0.05):
        out = []
        t = 0.0
        while t + win <= self.seconds:
            out.append((t, self.tone(c, freq, t, t + win)))
            t += win
        return out

    def dominant(self, c, t0, t1, around, span=0.04, steps=17):
        """Frequency near `around` with the highest level in the window."""
        best, bf = -1.0, around
        for i in range(steps):
            f = around * (1 - span + 2 * span * i / (steps - 1))
            a = self.tone(c, f, t0, t1)
            if a > best:
                best, bf = a, f
        return bf, best

    def crossings(self, c, t0, t1):
        """Times of rising zero crossings (interpolated) in samples."""
        x = self.ch[c][int(t0 * self.rate):int(t1 * self.rate)]
        out = []
        for i in range(1, len(x)):
            if x[i - 1] < 0 <= x[i]:
                out.append(i - 1 + (-x[i - 1]) / (x[i] - x[i - 1]))
        return out

    def longest_quiet(self, c, t0, t1, thresh=30):
        """Longest run of |sample| < thresh, in ms."""
        x = self.ch[c][int(t0 * self.rate):int(t1 * self.rate)]
        best = run = 0
        for v in x:
            if -thresh < v < thresh:
                run += 1
                if run > best:
                    best = run
            else:
                run = 0
        return best * 1000.0 / self.rate


def steady(a, c, f, t0, t1, win=0.25):
    """Median over windows of the best level near f, and the best frequency."""
    vals = []
    t = t0
    while t + win <= t1:
        vals.append(a.dominant(c, t, t + win, f, 0.02, 21)[::-1])
        t += win
    vals.sort()
    lvl, fr = vals[len(vals) // 2]
    return fr, lvl


def first_run(tl, level, gap=0.4):
    """Like span, for the first stretch above level (gaps under `gap` s join)."""
    on = [t for t, a in tl if a >= level]
    if not on:
        return None
    end = on[0]
    for t in on[1:]:
        if t - end > gap:
            break
        end = t
    return (on[0], end + 0.05)


def span(tl, level):
    """First and last time (end of window) where the level is above `level`."""
    on = [t for t, a in tl if a >= level]
    return (on[0], on[-1] + 0.05) if on else None


class Result:
    def __init__(self):
        self.lines, self.failed = [], 0

    def check(self, ok, what, detail=""):
        self.lines.append(f"  {'ok  ' if ok else 'FAIL'} {what}" + (f": {detail}" if detail else ""))
        if not ok:
            self.failed += 1
        return ok


def profile_audiotest(a, res):
    """examples/audiotest: tones 1000 Hz left, 1500 Hz right, 2000 Hz centre
    at half volume, 23 beeps of 3000 Hz, music A (220.5 Hz mono loop),
    crossfade to B (367.5 Hz left, 735 Hz right), a 250 ms stall, fade out."""
    res.check(a.seconds >= 9, "recording long enough", f"{a.seconds:.1f} s")
    tot = [a.rms(c, 0, a.seconds) for c in (0, 1)]
    res.check(min(tot) > 150, "not silent", f"rms L={tot[0]:.0f} R={tot[1]:.0f}")
    # Effects: where each tone sits.
    for f, name, lo, hi in ((1000, "left tone", 0, 1), (1500, "right tone", 1, 0)):
        tl = [(t, a.tone(lo, f, t, t + 0.05)) for t, _ in a.timeline(lo, f)]
        sp = first_run(tl, 3000, 0.2)
        if not res.check(sp is not None, f"{name} {f} Hz present"):
            continue
        t0, t1 = sp[0] + 0.1, sp[1] - 0.1
        lvl, other = a.tone(lo, f, t0, t1), a.tone(hi, f, t0, t1)
        df, _ = a.dominant(lo, t0, t1, f)
        res.check(abs(df - f) / f < 0.015, f"{name} frequency", f"{df:.0f} Hz")
        res.check(other < 0.05 * lvl, f"{name} only on its side", f"other/this = {other / lvl:.3f}")
        res.check(abs(sp[1] - sp[0] - 0.4) < 0.15, f"{name} lasts about 0.4 s", f"{sp[1] - sp[0]:.2f} s")
    sp = first_run(a.timeline(0, 2000), 1000, 0.2)
    if res.check(sp is not None, "centre tone present"):
        t0, t1 = sp[0] + 0.1, sp[1] - 0.1
        l, r = a.tone(0, 2000, t0, t1), a.tone(1, 2000, t0, t1)
        res.check(abs(l - r) < 0.08 * max(l, r), "centre tone balanced", f"L={l:.0f} R={r:.0f}")
        ref = a.tone(0, 1000, *(lambda s: (s[0] + 0.1, s[1] - 0.1))(first_run(a.timeline(0, 1000), 3000, 0.2)))
        res.check(0.25 < l / ref < 0.45, "volume 0.5 at the centre is about -9 dB", f"ratio {l / ref:.2f}")
    # Many voices: the beeps add up to far more than one voice.
    tl = a.timeline(0, 3000, 0.02)
    peak = max(v for _, v in tl)
    res.check(peak > 400, "voice burst heard (3000 Hz; phases of 23 voices add at random)", f"peak level {peak:.0f}")
    # Music A, steady part.
    tl = a.timeline(0, 220.5)
    sp = first_run(tl, 3000)  # a 50 ms window leaks about 1500 from the other tone
    if not res.check(sp is not None, "music A present"):
        return
    ta0 = sp[0] + 0.5
    # The crossfade starts where B's right channel (735 Hz, absent from A) first shows.
    ta1 = next((t for t, v in a.timeline(1, 735, 0.025) if t > ta0 + 1 and v > 150), sp[1]) - 0.1
    res.check(ta1 - ta0 > 2.0, "music A plays for more than 2 s", f"{ta1 - ta0:.1f} s")
    df, _ = a.dominant(0, ta0, ta1, 220.5, 0.04, 17)
    res.check(abs(df - 220.5) / 220.5 < 0.01, "music A frequency", f"{df:.1f} Hz")
    cr = a.crossings(0, ta0, ta1)
    iv = [b - c for c, b in zip(cr, cr[1:])]
    want = a.rate / 220.5
    worst = max(abs(v - want) for v in iv) if iv else 99
    res.check(iv and worst < 2.5, "music A loop seam regular (zero-crossing spacing)",
              f"{len(iv)} periods over {ta1 - ta0:.1f} s ({(ta1 - ta0) / 1.016:.1f} loops), worst deviation {worst:.2f} of {want:.1f} samples")
    q = a.longest_quiet(0, ta0, ta1)
    res.check(q < 1.0, "no gap in music A", f"longest quiet run {q:.2f} ms")
    # Music B: both channels, crossfade.
    tlb = a.timeline(0, 367.5)
    spb = span(tlb, 3000)
    if not res.check(spb is not None, "music B present"):
        return
    tb0 = spb[0] + 1.0  # after the crossfade
    tb1 = spb[1] - 0.8  # before the fade out
    res.check(tb1 - tb0 > 2.0, "music B plays for more than 2 s", f"{tb1 - tb0:.1f} s")
    (fl, lb), (fr, rb) = steady(a, 0, 367.5, tb0, tb1), steady(a, 1, 735, tb0, tb1)
    res.check(lb > 3000 and rb > 3000 and abs(fl - 367.5) < 4 and abs(fr - 735) < 8, "music B stereo (367.5 Hz left, 735 Hz right)", f"L={lb:.0f} at {fl:.1f} Hz, R={rb:.0f} at {fr:.1f} Hz")
    cross = [(t, a.tone(0, 220.5, t, t + 0.05), v) for (t, v) in tlb if sp[1] - 1.0 <= t <= spb[0] + 1.0]
    both = [t for t, x, y in cross if x > 600 and y > 600]
    res.check(len(both) >= 4, "crossfade overlaps A and B", f"{len(both) * 0.05:.2f} s with both above 600")
    # No dropouts in B through the stall and up to the fade out.
    ws = [a.rms(0, t, t + 0.02) for t in [tb0 + 0.02 * i for i in range(int((tb1 - tb0) / 0.02))]]
    ws.sort()
    med = ws[len(ws) // 2]
    res.check(ws[0] > 0.6 * med, "no dropout in B (stall included)", f"min/median 20 ms rms = {ws[0] / med:.2f}")
    # After a second IOP reset: music A again, then a 1000 Hz tone on top of it.
    late = [(t, v) for t, v in a.timeline(0, 1000) if t > spb[1] + 0.5 and v > 3000]
    res.check(bool(late), "a sample plays after the IOP reset", f"{len(late) * 0.05:.2f} s at 1000 Hz")
    if late:
        t1 = late[0][0]
        before = [v for t, v in a.timeline(0, 220.5) if spb[1] + 0.5 < t < t1 - 0.2 and v > 3000]
        after = [v for t, v in a.timeline(0, 220.5) if t > late[-1][0] + 0.2 and v > 3000]
        res.check(len(before) >= 4 and len(after) >= 8, "music plays before and after the reset's sample",
                  f"{len(before) * 0.05:.2f} s before, {len(after) * 0.05:.2f} s after")
    # Fade out: the end is quiet.
    res.check(a.rms(0, a.seconds - 1.0, a.seconds) < 0.05 * med, "faded out and silent at the end")



# --- The console's own formats (audio/snd) read back in Python ---------------

FILTERS = ((0, 0), (60, 0), (115, -52), (98, -55), (122, -60))


def spu_decode(blocks, nblocks=None):
    """SPU ADPCM blocks -> samples (list of int), stopping at an end flag."""
    h1 = h2 = 0
    out = []
    n = len(blocks) // 16 if nblocks is None else nblocks
    for b in range(n):
        blk = blocks[b * 16:b * 16 + 16]
        f, sh = (blk[0] >> 4), blk[0] & 15
        if f > 4:
            f = 0
        if sh > 12:
            sh = 9
        c1, c2 = FILTERS[f]
        for i in range(14):
            v = blk[2 + i]
            for nib in (v & 15, v >> 4):
                x = (nib - 16 if nib > 7 else nib) * 4096 >> sh
                p = max(-32768, min(32767, x + ((h1 * c1 + h2 * c2 + 32) >> 6)))
                h2, h1 = h1, p
                out.append(p)
        if blk[1] & 1:
            break
    return out


def read_bank(path):
    """name -> (rate, samples) of an RSND archive (every sound decoded)."""
    import struct
    d = open(path, "rb").read()
    count = struct.unpack_from("<H", d, 6)[0]
    dir_off, names_off = struct.unpack_from("<II", d, 8)
    out = {}
    for i in range(count):
        no, nl, rate, off, size, frames, _ = struct.unpack_from("<IHHIIII", d, dir_off + i * 24)
        name = d[names_off + no:names_off + no + nl].decode("utf-8", "replace")
        out[name] = (rate, spu_decode(d[off + 16:off + size])[:frames])
    return out


def read_music(path, seconds):
    """First `seconds` of an RMUS file as (rate, [L], [R])."""
    import struct
    d = open(path, "rb").read(2048 + 1_000_000)
    ch, = struct.unpack_from("<B", d, 6)
    rate, frames, loop, data_off, groups = struct.unpack_from("<IIIII", d, 8)
    n = min(groups, int(seconds * rate / 28) + 1)
    cols = [[] for _ in range(ch)]
    for c in range(ch):
        blocks = b"".join(d[data_off + (g * ch + c) * 16:data_off + (g * ch + c) * 16 + 16] for g in range(n))
        cols[c] = spu_decode(blocks, n)
    if ch == 1:
        cols.append(cols[0])
    return rate, cols[0], cols[1]


def write_wav(path, rate, chans):
    w = wave.open(path, "wb")
    w.setnchannels(len(chans))
    w.setsampwidth(2)
    w.setframerate(rate)
    inter = array.array("h")
    for fr in zip(*chans):
        inter.extend(fr)
    w.writeframes(inter.tobytes())
    w.close()


BANDS = [100 * 1.35 ** i for i in range(12)]  # 100 Hz .. about 3.4 kHz


def features(a, t0, t1, win=0.1):
    """Per-window band energies (both channels summed), normalized."""
    out = []
    t = t0
    while t + win <= t1:
        v = [a.tone(0, f, t, t + win) + a.tone(1, f, t, t + win) for f in BANDS]
        n = math.sqrt(sum(x * x for x in v)) or 1.0
        out.append([x / n for x in v])
        t += win
    return out


def similarity(fa, fb):
    n = min(len(fa), len(fb))
    return sum(sum(x * y for x, y in zip(fa[i], fb[i])) for i in range(n)) / n if n else 0.0


def envelope(x, rate, win=0.01):
    n = int(rate * win)
    return [math.sqrt(sum(v * v for v in x[i:i + n]) / n) for i in range(0, len(x) - n, n)]


def pearson(a, b):
    n = min(len(a), len(b))
    a, b = a[:n], b[:n]
    ma, mb = sum(a) / n, sum(b) / n
    num = sum((x - ma) * (y - mb) for x, y in zip(a, b))
    den = math.sqrt(sum((x - ma) ** 2 for x in a) * sum((y - mb) ** 2 for y in b))
    return num / den if den else 0.0


def profile_sndtest(a, res, music=None, bank=None):
    """cmd/sndtest scripted by tests/sndtest.steps: the Prontera theme from
    the start, then (music ducked) a sword hit at the left, a Poring attack
    at the right, the level-up jingle and a coin at the centre."""
    res.check(a.seconds >= 12, "recording long enough", f"{a.seconds:.1f} s")
    res.check(min(a.rms(0, 0, a.seconds), a.rms(1, 0, a.seconds)) > 100, "not silent")
    # Music: the recording's first 5 s against the file's own decode.
    if music:
        rate, l, r = read_music(music, 9)
        tmp = "/tmp/audiocheck-music.wav"
        write_wav(tmp, rate, [l, r])
        ref = Audio(tmp)
        want = features(ref, 0.5, 4.5)
        best, bl = -1, 0
        for lag in range(0, 40):  # the fade in and the capture start differ by up to ~3 s
            got = features(a, 0.5 + lag * 0.1, 4.5 + lag * 0.1)
            sim = similarity(want, got)
            if sim > best:
                best, bl = sim, lag
        res.check(best > 0.9, "the Prontera theme is playing (band energies match the file's decode)",
                  f"similarity {best:.3f} at {bl * 0.1:.1f} s offset")
    # Effects: bursts above the ducked music, in time order.
    win = 0.05
    n = int(a.seconds / win)
    lv = [(a.rms(0, i * win, (i + 1) * win), a.rms(1, i * win, (i + 1) * win)) for i in range(n)]
    tail = sorted(max(x, y) for x, y in lv[int(6.5 / win):])
    base = tail[len(tail) // 4] or 1.0
    bursts, i = [], int(6.0 / win)
    while i < n:
        if max(lv[i]) > 3.0 * base and max(lv[i]) > 600:
            j = i
            while j < n and (max(lv[j]) > 1.5 * base or j - i < 2 or any(max(lv[k]) > 3.0 * base for k in range(j, min(n, j + 6)))):
                j += 1
            bursts.append((i * win, j * win))
            i = j + 4
        else:
            i += 1
    res.check(len(bursts) == 4, "four effects heard after the music was ducked", f"{len(bursts)} bursts: " +
              ", ".join(f"{b0:.2f}-{b1:.2f}" for b0, b1 in bursts))
    if len(bursts) < 4:
        return
    names = ["_hit_sword.wav", "poring_attack.wav", "levelup.wav", "effect/ef_coin1.wav"]
    pans = ["left", "right", "centre", "centre"]
    for (b0, b1), name, pan in zip(bursts, names, pans):
        l, r = a.rms(0, b0, b1), a.rms(1, b0, b1)
        if pan == "left":
            ok = l > 2.5 * r
        elif pan == "right":
            ok = r > 2.5 * l
        else:
            ok = abs(l - r) < 0.25 * max(l, r)
        res.check(ok, f"{name} at the {pan}", f"L={l:.0f} R={r:.0f}")
        if bank and name in bank:
            rate, x = bank[name]
            want = envelope(x, rate)
            m = [(a.rms(0, t, t + 0.01) + a.rms(1, t, t + 0.01)) for t in [max(0, b0 - 0.1) + 0.01 * k for k in range(len(want) + 20)]]
            best = max(pearson(want, m[k:k + len(want)]) for k in range(0, 20))
            res.check(best > 0.8, f"{name} has the sound's own envelope", f"correlation {best:.2f}")


PROFILES = {"audiotest": profile_audiotest, "sndtest": profile_sndtest}


def report(a, freqs):
    print(f"{a.seconds:.2f} s, {a.rate} Hz, {len(a.ch)} ch")
    step = 0.1
    t = 0.0
    while t < a.seconds:
        row = f"{t:6.2f} rms {a.rms(0, t, t + step):7.0f} {a.rms(1, t, t + step):7.0f}"
        for f in freqs:
            row += f" | {f:g}: {a.tone(0, f, t, t + step):6.0f} {a.tone(1, f, t, t + step):6.0f}"
        print(row)
        t += step


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("wav")
    ap.add_argument("freqs", nargs="*", type=float)
    ap.add_argument("--profile", choices=sorted(PROFILES))
    ap.add_argument("--music", help="sndtest: the .mus file that plays")
    ap.add_argument("--bank", help="sndtest: the .snd archive")
    ap.add_argument("--report", action="store_true")
    args = ap.parse_args()
    a = Audio(args.wav)
    if args.report or not args.profile:
        report(a, args.freqs)
        return 0
    res = Result()
    if args.profile == "sndtest":
        profile_sndtest(a, res, args.music, read_bank(args.bank) if args.bank else None)
    else:
        PROFILES[args.profile](a, res)
    print("\n".join(res.lines))
    print(f"audiocheck {args.profile}: {'ok' if not res.failed else f'FAIL ({res.failed} checks)'}")
    return 1 if res.failed else 0


if __name__ == "__main__":
    sys.exit(main())
