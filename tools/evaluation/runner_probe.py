# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 alibaba/open-code-review Contributors

import json
import os
from pathlib import Path
import re


CGROUP = Path("/sys/fs/cgroup")
CONTROLLERS = {"cpu", "cpuset", "io", "memory", "pids", "hugetlb", "misc", "rdma", "dmem"}
LIMITS = {
    "memory.max": r"(?:max|[0-9]{1,20})",
    "memory.swap.max": r"(?:max|[0-9]{1,20})",
    "cpu.max": r"(?:max|[0-9]{1,20}) [0-9]{1,20}",
    "pids.max": r"(?:max|[0-9]{1,20})",
}


def read(path):
    try:
        with path.open(encoding="ascii", errors="replace") as stream:
            return stream.read(1024 * 1024).strip()
    except OSError:
        return ""


def allowed(value, pattern):
    return value if re.fullmatch(pattern, value) else None


def report():
    host = os.uname()
    release = dict(line.split("=", 1) for line in read(Path("/etc/os-release")).splitlines() if "=" in line)
    memory = re.search(r"^MemTotal:[ \t]+([0-9]{1,16}) kB$", read(Path("/proc/meminfo")), re.M)
    mounts = {}
    filesystem_types = set()
    cgroup_root = None
    for line in read(Path("/proc/self/mountinfo")).splitlines():
        left, _, right = line.partition(" - ")
        fields, filesystem = left.split(), right.split()
        if len(fields) < 6 or not filesystem:
            continue
        filesystem_types.add(filesystem[0])
        if fields[4] in {"/", "/sys/fs/cgroup"}:
            mounts[fields[4]] = {
                "type": allowed(filesystem[0], r"[a-z0-9_]{1,24}"),
                "flags": sorted(set(fields[5].split(",")) & {"ro", "rw", "nosuid", "nodev", "noexec"}),
            }
        if fields[4] == "/sys/fs/cgroup" and filesystem[0] == "cgroup2":
            cgroup_root = fields[3]

    version = "hybrid" if {"cgroup", "cgroup2"} <= filesystem_types else (
        "v2" if "cgroup2" in filesystem_types else "v1" if "cgroup" in filesystem_types else "unknown"
    )
    membership = next((line[3:] for line in read(Path("/proc/self/cgroup")).splitlines() if line.startswith("0::/")), "")
    scope = None
    # Do not log cgroup paths or translate a nonstandard mount root by guesswork.
    if cgroup_root == "/" and allowed(membership, r"(?:/[A-Za-z0-9_@:.\x2d]+)+"):
        parts = membership[1:].split("/")
        if not {".", ".."}.intersection(parts):
            scope = CGROUP.joinpath(*parts)
    values = {}
    for name, pattern in LIMITS.items():
        path = scope / name if scope else None
        if path is None:
            values[name] = {"present": None, "readable": None, "value": None}
        else:
            value = allowed(read(path), pattern)
            values[name] = {"present": path.is_file(), "readable": os.access(path, os.R_OK), "value": value}

    return {
        "runner_label": "ubuntu-24.04",
        "os_id": allowed(release.get("ID", "").strip('"'), r"[a-z0-9_-]{1,24}"),
        "os_version": allowed(release.get("VERSION_ID", "").strip('"'), r"[0-9.]{1,16}"),
        "kernel": allowed(host.release, r"[A-Za-z0-9._+\-]{1,80}"),
        "architecture": allowed(host.machine, r"[A-Za-z0-9_]{1,24}"),
        "host_cpu_count": os.cpu_count(),
        "host_memory_kib": int(memory[1]) if memory else None,
        "mounts": mounts,
        "cgroup_version": version,
        "root_controllers": sorted(CONTROLLERS.intersection(read(CGROUP / "cgroup.controllers").split())),
        "job_controllers": sorted(CONTROLLERS.intersection(read(scope / "cgroup.controllers").split())) if scope else None,
        "job_cgroup_files": values,
        "docker_cli_present": any(Path(path).is_file() for path in ("/usr/bin/docker", "/usr/local/bin/docker")),
        "docker_socket_path_present": os.path.lexists("/run/docker.sock"),
        "candidate_enforcement": "UNVERIFIED",
    }


if __name__ == "__main__":
    print(json.dumps(report(), sort_keys=True))
