# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 alibaba/open-code-review Contributors

import json
from pathlib import Path


EXPECTED = {
    "uid": 65534,
    "gid": 65534,
    "network": "none",
    "source_mount": "read-only",
    "tools_mount": "read-only",
    "memory_bytes": 2147483648,
    "memory_plus_swap_bytes": 2147483648,
    "additional_swap_bytes": 0,
    "cpus": 2,
    "pids": 128,
    "output_type": "tmpfs",
    "output_bytes": 67108864,
    "image_reference": None,
    "credentials": False,
    "store_access": False,
    "host_sockets": False,
}


if __name__ == "__main__":
    try:
        raw = Path(__file__).with_name("contract.json").read_text(encoding="utf-8")
        pairs = json.loads(raw, object_pairs_hook=list)
        actual = dict(pairs)
        if len(pairs) != len(EXPECTED) or actual.keys() != EXPECTED.keys():
            raise ValueError
        if any(type(actual[key]) is not type(value) or actual[key] != value for key, value in EXPECTED.items()):
            raise ValueError
    except (OSError, ValueError, TypeError):
        raise SystemExit("Frozen evaluation configuration mismatch") from None
    print("Frozen configuration verified; exact image identity and runtime enforcement: UNVERIFIED")
