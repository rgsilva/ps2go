#!/usr/bin/env python3
"""Tests of mkiso.py's size limits (sparse files, nothing large is written).

    python3 -I tools/mkiso_test.py
"""
import importlib.util
import os
import sys
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("mkiso", os.path.join(os.path.dirname(os.path.abspath(__file__)), "mkiso.py"))
mkiso = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mkiso)


class Limits(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.elf = self.file("A.ELF", 4096)
        self.out = os.path.join(self.dir.name, "out.iso")
        with open(self.out, "wb") as f:
            f.write(b"keep")

    def tearDown(self):
        self.dir.cleanup()

    def file(self, name, size):
        p = os.path.join(self.dir.name, name)
        with open(p, "wb") as f:
            f.truncate(size)
        return p

    def refused(self, extras):
        with self.assertRaises(SystemExit):
            mkiso.build(self.out, self.elf, extras, "T", "A.ELF")
        with open(self.out, "rb") as f:
            self.assertEqual(f.read(), b"keep", "the output was opened before the check")

    def test_file_over_2gib(self):
        self.refused([self.file("BIG.DAT", 1 << 31)])

    def test_image_over_4gib(self):
        self.refused([self.file(f"P{k}.DAT", 3 << 29) for k in range(3)])  # 1.5 GiB each

    def test_image_just_over_by_overhead(self):
        # Two files whose sum fits in 4 GiB but not with the system area,
        # the directory and the ELF.
        self.refused([self.file("P1.DAT", mkiso.FILE_MAX), self.file("P2.DAT", mkiso.FILE_MAX - 100 * mkiso.SECTOR)])

    def test_small_image(self):
        total = mkiso.build(self.out, self.elf, [self.file("S.DAT", 5000)], "T", "A.ELF")
        self.assertEqual(os.path.getsize(self.out), total * mkiso.SECTOR)
        names = [e[0] for e in mkiso.listing(self.out)[3]]
        self.assertEqual(sorted(names), ["A.ELF", "S.DAT", "SYSTEM.CNF"])


if __name__ == "__main__":
    unittest.main(verbosity=1)
