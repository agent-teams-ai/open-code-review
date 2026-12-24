# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 alibaba/open-code-review Contributors

"""Collect quiescent output into a private spool; never print or upload it."""

from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import sys
import tempfile


MAX_BYTES = 64 * 1024 * 1024
MAX_ENTRIES = 4096
MAX_DEPTH = 16
CHUNK = 64 * 1024
SAFE_NAME = re.compile(r"[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}")
RESERVED = {"CON", "PRN", "AUX", "NUL"} | {f"{stem}{n}" for stem in ("COM", "LPT") for n in range(10)}


class Rejected(ValueError):
    pass


def signature(info):
    return (info.st_dev, info.st_ino, info.st_mode, info.st_nlink, info.st_size, info.st_mtime_ns, info.st_ctime_ns)


def validate_name(name, seen):
    if not SAFE_NAME.fullmatch(name) or name.endswith(".") or name.split(".", 1)[0].upper() in RESERVED:
        raise Rejected("unsafe entry name")
    folded = name.lower()
    if folded in seen:
        raise Rejected("ambiguous entry names")
    seen.add(folded)


class LinuxTree:
    @contextmanager
    def open(self, name, parent=None):
        # O_PATH inspects the inode without opening a device, pipe or socket.
        flags = os.O_PATH | os.O_NOFOLLOW | os.O_CLOEXEC
        fd = os.open(name, flags, dir_fd=parent)
        try:
            yield fd
        finally:
            os.close(fd)

    def info(self, fd):
        return os.fstat(fd)

    def mount_id(self, fd):
        with Path(f"/proc/self/fdinfo/{fd}").open(encoding="ascii") as stream:
            for line in stream:
                if line.startswith("mnt_id:"):
                    return int(line.split(":", 1)[1])
        raise Rejected("mount identity unavailable")

    @contextmanager
    def names(self, fd):
        directory = os.open(".", os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=fd)
        try:
            with os.scandir(directory) as entries:
                yield (entry.name for entry in entries)
        finally:
            os.close(directory)

    @contextmanager
    def read(self, fd, expected):
        # Reopen the pinned inode, not a Candidate-selected pathname.
        with open(f"/proc/self/fd/{fd}", "rb", buffering=0) as source:
            if signature(os.fstat(source.fileno())) != signature(expected):
                raise Rejected("opened file changed")
            yield source


def collect(source, spool_parent):
    """Return a private spool Path after full validation, or raise without a result.

    Linux only. Trusted launcher supplies absolute paths, verifies the source
    mount and quiescence, and owns both parent paths. Caller keeps results private.
    """
    if sys.platform != "linux":
        raise Rejected("Linux descriptor and mount identity support required")
    return _collect(LinuxTree(), Path(source), Path(spool_parent))


def _collect(tree, source, spool_parent):
    if not source.is_absolute() or not spool_parent.is_absolute():
        raise Rejected("absolute input paths required")
    parent = spool_parent.resolve(strict=True)
    source_path = source.resolve(strict=True)
    if source_path == parent or source_path in parent.parents:
        raise Rejected("spool overlaps output tree")
    with tree.open(source) as root:
        if not stat.S_ISDIR(tree.info(root).st_mode):
            raise Rejected("output root is not a directory")
        mount = tree.mount_id(root)
        stage = Path(tempfile.mkdtemp(prefix="ocr-output-", dir=parent))
        try:
            files = stage / "files"
            files.mkdir(mode=0o700)
            entries = []
            counters = {"entries": 0, "bytes": 0}
            walk(tree, root, mount, files, (), counters, entries)
            manifest = {"schema": 1, "total_bytes": counters["bytes"], "files": sorted(entries, key=lambda x: x["path"])}
            with (stage / "manifest.json").open("x", encoding="utf-8", newline="\n") as output:
                json.dump(manifest, output, sort_keys=True, separators=(",", ":"))
                output.write("\n")
            return stage
        except BaseException:
            shutil.rmtree(stage)
            raise


def walk(tree, fd, mount, destination, parts, counters, entries):
    before = signature(tree.info(fd))
    names = set()
    with tree.names(fd) as children:
        for name in children:
            validate_name(name, names)
            path = (*parts, name)
            counters["entries"] += 1
            if counters["entries"] > MAX_ENTRIES or len(path) > MAX_DEPTH:
                raise Rejected("entry or depth limit exceeded")
            target = destination / name
            with tree.open(name, fd) as child:
                info = tree.info(child)
                if tree.mount_id(child) != mount:
                    raise Rejected("mount crossing")
                if stat.S_ISDIR(info.st_mode):
                    target.mkdir(mode=0o700)
                    walk(tree, child, mount, target, path, counters, entries)
                    if signature(tree.info(child)) != signature(info):
                        raise Rejected("directory changed during collection")
                elif stat.S_ISREG(info.st_mode) and info.st_nlink == 1:
                    entries.append(copy_file(tree, child, info, target, path, counters))
                else:
                    raise Rejected("non-regular file or hard link")
    if before != signature(tree.info(fd)):
        raise Rejected("directory changed during collection")


def copy_file(tree, fd, info, target, path, counters):
    if info.st_size < 0 or info.st_size > MAX_BYTES - counters["bytes"]:
        raise Rejected("output byte limit exceeded")
    digest = hashlib.sha256()
    copied = 0
    with tree.read(fd, info) as source, target.open("xb") as output:
        while chunk := source.read(min(CHUNK, info.st_size - copied + 1)):
            copied += len(chunk)
            if copied > info.st_size or copied > MAX_BYTES - counters["bytes"]:
                raise Rejected("file grew or byte limit exceeded")
            digest.update(chunk)
            output.write(chunk)
    if copied != info.st_size or signature(tree.info(fd)) != signature(info):
        raise Rejected("file changed during collection")
    counters["bytes"] += copied
    return {"path": "/".join(path), "bytes": copied, "sha256": digest.hexdigest()}
