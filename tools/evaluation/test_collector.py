# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 alibaba/open-code-review Contributors

from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import socket
import stat
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import collector


class FixtureTree:
    """Ordinary-directory fixture adapter, never used for runtime collection."""

    @contextmanager
    def open(self, name, parent=None):
        yield Path(name) if parent is None else parent / name

    def info(self, path):
        return path.lstat()

    def mount_id(self, path):
        return path.lstat().st_dev

    @contextmanager
    def names(self, path):
        yield (child.name for child in path.iterdir())

    @contextmanager
    def read(self, path, expected):
        with path.open("rb") as stream:
            yield stream


class CollectorTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name).resolve()
        self.source = root / "source"
        self.source.mkdir()
        self.spool = root / "spool"
        self.spool.mkdir()
        self.tree = collector.LinuxTree() if sys.platform == "linux" else FixtureTree()

    def collect(self):
        return collector._collect(self.tree, self.source, self.spool)

    def rejects(self):
        with self.assertRaises(collector.Rejected):
            self.collect()
        self.assertEqual(list(self.spool.iterdir()), [])

    def test_nested_manifest_bytes_and_digests_are_deterministic(self):
        directory = self.source / "nested"
        directory.mkdir()
        (directory / "item.txt").write_bytes(b"abc")
        (self.source / "alpha").write_bytes(b"first")
        first = self.collect()
        manifest = (first / "manifest.json").read_bytes()
        self.assertEqual(manifest, (self.collect() / "manifest.json").read_bytes())
        self.assertEqual(json.loads(manifest), {"schema": 1, "total_bytes": 8, "files": [
            {"path": "alpha", "bytes": 5, "sha256": hashlib.sha256(b"first").hexdigest()},
            {"path": "nested/item.txt", "bytes": 3, "sha256": hashlib.sha256(b"abc").hexdigest()},
        ]})
        self.assertEqual((first / "files/nested/item.txt").read_bytes(), b"abc")

    def test_empty(self):
        self.assertEqual(json.loads((self.collect() / "manifest.json").read_bytes()), {
            "schema": 1, "total_bytes": 0, "files": [],
        })

    def test_unsafe_names(self):
        for name in ("..", "../item", "nested/../item", "/item", "..\\item", "bad\nname", "C:ads", "NUL.txt", "file."):
            with self.subTest(name=name), patch.object(self.tree, "names", return_value=self.names_fixture(name)):
                self.rejects()

    @staticmethod
    @contextmanager
    def names_fixture(name):
        yield iter([name])

    def test_case_collision(self):
        seen = set()
        collector.validate_name("File", seen)
        with self.assertRaises(collector.Rejected):
            collector.validate_name("file", seen)

    def rejected_type_fixture(self, mode):
        target = self.source / "entry"
        target.touch()
        original_info = self.tree.info

        def fake_info(handle):
            info = original_info(handle)
            if info.st_ino == target.stat().st_ino:
                attrs = {key: getattr(info, key) for key in dir(info) if key.startswith("st_")}
                attrs["st_mode"] = mode
                return SimpleNamespace(**attrs)
            return info

        with patch.object(self.tree, "info", side_effect=fake_info), patch.object(self.tree, "read") as read:
            self.rejects()
            read.assert_not_called()

    def test_symlink(self):
        if sys.platform == "linux":
            (self.source / "entry").symlink_to(self.spool / "missing")
            self.rejects()
        else:
            self.rejected_type_fixture(stat.S_IFLNK)

    def test_special_files(self):
        if sys.platform == "linux":
            fifo = self.source / "fifo"
            os.mkfifo(fifo)
            self.rejects()
            fifo.unlink()
            with socket.socket(socket.AF_UNIX) as endpoint:
                endpoint.bind(str(self.source / "sock"))
                self.rejects()
            (self.source / "sock").unlink()
        self.rejected_type_fixture(stat.S_IFCHR)

    def test_hard_link(self):
        original = self.source / "original"
        original.touch()
        os.link(original, self.source / "linked")
        self.rejects()

    def test_oversized_file(self):
        with (self.source / "big").open("wb") as stream:
            stream.truncate(collector.MAX_BYTES + 1)
        self.rejects()

    def test_exact_limit(self):
        with (self.source / "exact").open("wb") as stream:
            stream.truncate(collector.MAX_BYTES)
        spool = self.collect()
        self.assertEqual((spool / "files/exact").stat().st_size, collector.MAX_BYTES)

    def test_total_size_overflow(self):
        for name in ("one", "two"):
            with (self.source / name).open("wb") as stream:
                stream.truncate(collector.MAX_BYTES // 2 + 1)
        self.rejects()

    def test_excessive_entry_count(self):
        for name in ("one", "two"):
            (self.source / name).touch()
        with patch.object(collector, "MAX_ENTRIES", 1):
            self.rejects()

    def test_mount_crossing_fixture(self):
        (self.source / "entry").touch()
        with patch.object(self.tree, "mount_id", side_effect=(1, 2)):
            self.rejects()

    def test_short_read_does_not_publish(self):
        (self.source / "entry").write_bytes(b"data")
        with patch.object(self.tree, "read", return_value=self.short_read()):
            self.rejects()

    @staticmethod
    @contextmanager
    def short_read():
        import io

        yield io.BytesIO(b"short"[:1])

    def test_platform_entry_point(self):
        if sys.platform == "linux":
            self.assertTrue(collector.collect(self.source, self.spool).is_dir())
        else:
            with self.assertRaisesRegex(collector.Rejected, "Linux descriptor"):
                collector.collect(self.source, self.spool)
