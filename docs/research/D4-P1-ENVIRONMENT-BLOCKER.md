# D4-P1 — Environment blocker evidence

Status: `D4_P1_BLOCKED — ENVIRONMENT_UNAVAILABLE`
Recorded: 2026-11-28T14:43Z (last probe), host `MINGW64_NT-10.0-19045 x86_64`
No source modification, no clone, no toolchain install, no commit, no API key, no paid inference.

## Authorization record (given, not inferred)

> D4-P1 is approved as an offline-only native-reuse spike with the eight agreed engineering gates.
> Use `5da4f4f9` as the base and re-verify the affected source-reading and search contracts.
> You have permission to clone our maintained OCR repository and provision its pinned Go toolchain
> and required dependencies in an isolated environment.

Approved base: `5da4f4f9f2ef08a3a9f0f77a09e7252ab3647a54` (maintained `agent-teams-ai/open-code-review`).
Module requirement at that base: `go 1.26.11` (verified by reading `go.mod` at both candidate SHAs earlier).

## Blocker

TCP egress from this host is unavailable: every HTTPS endpoint fails with `curl` exit 28 /
status `000`, by hostname and by literal IP, while DNS resolution and ICMP succeed. Containers
share the same blocked path. The two required assets — the exact source tree and the Go module
set — can therefore not be obtained.

### Egress probe matrix

| Target | Result |
|---|---|
| `https://raw.githubusercontent.com` | 000 |
| `https://github.com` | 000 |
| `https://codeload.github.com` | 000 |
| `https://api.github.com` (via `gh`) | `dial tcp 20.250.119.72:443: connectex ... failed` |
| `https://go.dev` | 000 |
| `https://proxy.golang.org` | 000 |
| `https://storage.googleapis.com` | 000 |
| `https://1.1.1.1` | 000 |
| `https://raw.githubusercontent.com` forced to `185.199.108.133` | 000 |
| `http://example.com` (port 80) | 000 |
| `ping 8.8.8.8` | 0% loss, 34–38 ms |
| `nslookup api.github.com` | resolves (20.250.119.72) |

Not a DNS fault, not a port-443-only fault, not a proxy misconfiguration: WinHTTP is
`Direct access (no proxy server)`, `ProxyEnable=0`, and no local proxy listener exists on
1080/1081/2080/3128/7890/7891/7897/8080/8081/8888/8889/10808/10809. The only loopback
listeners are 1434 (SQL Server), 5354, 18080 (unrelated container), 19099 (refused as
HTTP and SOCKS5 proxy) and Docker's ephemeral range.

### Local asset inventory

| Asset | State |
|---|---|
| OCR clone | absent (`git clone` failed at connect; `D:/Project/_d4p1/ocr` not created) |
| Previous clones/backups | none; no `llmloop` directory and no `open-code-review` tree anywhere under `D:/Project` (depth-limited searches) |
| Go on PATH | absent |
| `C:\Program Files\Go`, `C:\Go`, `%LOCALAPPDATA%\Programs\Go`, scoop, chocolatey | absent |
| `winget` / `scoop` / `choco` | absent |
| `GOROOT` / `GOPATH` / `GOMODCACHE` on host | unset; `%USERPROFILE%\go\pkg\mod` absent |
| Docker daemon | UP (`desktop-linux`), containers running |
| `golang:1.27.4-alpine` image | present, `go version go1.27.4 linux/amd64`, **no git** |
| Module cache inside that image | empty (0 entries) |
| `m2-ocr-rr7:local` | runtime image only; no `go.mod`, no source tree, empty `/m2` |
| Container egress | blocked (same timeout as host) |
| WSL | only `docker-desktop` distro; no general-purpose distro |

## Consequence for the eight gates

All eight gates are **UNRUN**. None is FAILED, none is PASS. Specifically:

- G1/G3/G4/G5 need the real `internal/llmloop` + `internal/tool` source at `5da4f4f9`; the
  contract re-verification (Task/Deps, grace, compression, `SetManagedContextExclusions`,
  `code_search`/`file_find`/`filereader` changes, `go.mod` delta) cannot be performed against
  the approved commit.
- G2/G8 need the tool implementations and their fixtures present locally.
- G6 needs the parent baseline built to compare `ocr review` / `--analysis`.
- G7 is meaningless without the base tree.

Compiling, running or reporting any gate from memory of the D4-P0.1 review would violate the
brief's requirement that gates be proven by actual execution.

## Resume plan (once egress returns, or an offline bundle is supplied)

Offline bundle alternative, if the network stays down — either of:

1. `git bundle` of `5da4f4f9` (full tree) + a tarball of a populated `GOMODCACHE` for that
   `go.mod`/`go.sum`, or
2. an equivalent source archive plus vendored dependencies (`go mod vendor` output), which keeps
   `go.mod`/`go.sum` unmodified.

Then, in order:

```bash
git clone https://github.com/agent-teams-ai/open-code-review.git D:/Project/_d4p1/ocr
cd D:/Project/_d4p1/ocr && git checkout 5da4f4f9f2ef08a3a9f0f77a09e7252ab3647a54
git worktree add -b research/d4-p1-native-requirements-spike D:/Project/_d4p1/p1 5da4f4f9...
# toolchain: official go1.26.11.windows-amd64.zip verified against the published SHA-256,
# installed under D:/Project/_d4p1/toolchain, invoked by absolute path (no PATH change),
# or golang:1.27.4-alpine with git added, for a linux/amd64 build
go version && go env GOVERSION GOOS GOARCH GOMOD
go mod download
go build ./... && go test ./internal/tool/... ./internal/llmloop/...   # baseline green check
```

Only after the baseline builds may the `internal/requirementstask` spike, the hidden
`ocr requirements` registration and the G1–G8 tests be written.
