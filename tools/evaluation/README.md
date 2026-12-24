# OCR evaluation preparation

The evaluation preparation workflow is limited to the designated same-repository Draft PR to `main`. It reports host capabilities, checks the frozen configuration, and tests the output collector with temporary synthetic files. It does not publish artifacts. The normal Managed OCR `verify` job remains required before merge. Its loopback fixture qualification is an engineering check.

## Runtime admission contract

Every control below is **UNVERIFIED**. Host measurements cannot establish container enforcement. Rootless Docker with systemd cgroup v2 delegation is preferred. A rootful alternative would need explicit approval and equivalent verified process, namespace, mount, seccomp/LSM and resource controls. That alternative trusts a root-privileged guest daemon/runtime as well as the guest kernel and GitHub-managed VM boundary.

| Requirement | Eventual enforcement and evidence |
| --- | --- |
| UID/GID `65534:65534` | Set container identity; prove real/effective IDs, supplemental groups and host mapping. |
| Network none | Dedicated `none` network namespace; only loopback, no non-loopback routes, proxies or host sockets. |
| Source and tools read-only | Stage independently, bind explicitly read-only without submounts, verify hashes and mount flags. |
| Memory 2 GiB; total memory plus swap 2 GiB | Enforce both runtime limits and verify `memory.max=2147483648` and `memory.swap.max=0` in the Candidate's own cgroup. |
| CPU 2, PIDs 128 | Verify `cpu.max=200000 100000` and `pids.max=128` in the Candidate's own cgroup. |
| `/output` 64 MiB | Private bind of a host-owned 67108864-byte tmpfs, `nodev,nosuid,noexec`, correct mapped ownership, no extra swap, verified cap and lifetime. |
| Immutable image | Authorize and verify exact repository and immutable platform digest before use. `null` in the preparation contract explicitly means missing approved identity; no tag substitution. |
| Credentials, Store and host sockets inaccessible | Separate trusted staging and execution jobs. No credential/Store mounts, host sockets, or inherited environment; inspect exact allowed process environment names and mount table. |
| Additional sandbox restrictions | Read-only root, no capabilities, no new privileges, no host PID/IPC, no device passthrough or privileged mode; verify process status, namespaces and mount/device policy. |

A future separately authorized Candidate job must not receive repository/workflow tokens, Store access or provider credentials. Any credentialed inference must run in a separately authorized service or workflow with its own VM and must have no credential path to Candidate. Do not publish raw source variants, evaluator data, or output in public logs or artifacts.

`collector.collect(source, spool_parent)` returns a private spool only on successful validation. It requires Linux descriptor and mount identity support and trusted absolute input paths. A future trusted launcher must prove the output mount and writer quiescence first; the collector neither creates the mount nor establishes quiescence. It rejects links, unusual names/types, mount crossings, unstable files, and excess logical bytes, depth or entries. Its manifest records copied files and hashes. The launcher must separately bind that manifest to exact runtime and input identities, evidence and exit status, and use an approved restricted retention location. Runtime capture and retention are unverified.
