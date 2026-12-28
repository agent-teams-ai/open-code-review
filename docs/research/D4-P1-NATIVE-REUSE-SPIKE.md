# D4-P1 — Offline native OCR reuse spike

**Verdict: `D4_P1_GO — NATIVE_REUSE_SPIKE_QUALIFIED`** (G1–G8 pass, all evidence below produced by execution)

- Approved base: `5da4f4f9f2ef08a3a9f0f77a09e7252ab3647a54` (`agent-teams-ai/open-code-review`, "fix(managed): preserve tracked inventory and hard context exclusions (#12)")
- Branch: `research/d4-p1-native-requirements-spike` (isolated worktree over a fresh clone; maintained `main`, Alibaba upstream, ReviewRouter, the account gateway, M2 PR #2 and the D3 evidence are untouched)
- Toolchain: `go1.26.11 windows/amd64`, official archive, SHA-256 verified before extraction, installed under an isolated directory and invoked by absolute path (no machine-wide PATH change)
- Offline only: no provider, no credential, no API key, no paid inference. The only model transport is a deterministic in-process script.

## 1. Environment recovery

The first attempt was blocked: the host lost all outbound TCP while DNS and ICMP still worked, so neither the source tree nor the Go module set could be fetched. That blocker is preserved verbatim in [`D4-P1-ENVIRONMENT-BLOCKER.md`](D4-P1-ENVIRONMENT-BLOCKER.md). On resumption the same bounded probe (DNS → TCP → TLS → HTTP) succeeded, and provisioning proceeded directly:

```bash
git clone https://github.com/agent-teams-ai/open-code-review.git <dir>/ocr
git -C <dir>/ocr checkout 5da4f4f9f2ef08a3a9f0f77a09e7252ab3647a54
git -C <dir>/ocr worktree add -b research/d4-p1-native-requirements-spike <dir>/p1 5da4f4f9...
# official go1.26.11.windows-amd64.zip, sha256 71ae086f0137e665f855a811cc119152b6a783e0bbc1b906e709f46d80141eb0
go env GOVERSION GOOS GOARCH   # go1.26.11 / windows / amd64
go mod download && go build ./...   # baseline builds; go.mod and go.sum unchanged
```

The module requirement is identical at both candidate bases (`go 1.26.11`), so the base choice did not change the toolchain. No insecure TLS, no checksum bypass, no module graph edit.

## 2. What was built

| File | Lines (code) |
|---|---|
| `internal/requirementstask/scope.go` | authorized inventory, path normalization, exclusion installation |
| `internal/requirementstask/candidate.go` | immutable candidate identity and requirement set |
| `internal/requirementstask/git.go` | read-only `rev-parse` / `ls-tree` plumbing |
| `internal/requirementstask/evidence.go` | observation log (returned source windows only) |
| `internal/requirementstask/findings.go` | validated findings, atomic store, freshness check |
| `internal/requirementstask/tools.go` | tool defs, executor, 8 KiB admission envelope |
| `internal/requirementstask/runner.go` | real `llmloop` wiring, request-admission counter |
| `internal/requirementstask/offline.go` | deterministic scripted transport (spike only) |
| `internal/requirementstask/artifact.go`, `util.go`, `prompts.go` | result document, helpers, embedded prompts |
| `internal/requirementstask/prompts/*.md` | 5 prompts, 26 lines |
| `cmd/opencodereview/requirements.go` | hidden `ocr requirements` command |
| `cmd/opencodereview/root.go` | **+1 line**: `rootCmd.AddCommand(requirementsCmd)` |

**Actual size:** 1,334 implementation lines (+108 for the command) and 913 test lines — above the plan's 880–1,180 / 560–750 estimate. The overrun is in the parts the plan had budgeted loosely: the status envelope and its byte-solving cap, the observation/evidence binding, and the offline transport. **Shared delta: exactly one registration line; `go.mod`, `go.sum`, `internal/llmloop`, `internal/behaviortask` and `internal/tool` are unmodified.**

Reused without forking: `llmloop.Task` / `llmloop.Deps` / `llmloop.Run`, `tool.Registry` with the native `FileRead`/`FileFind`/`CodeSearch`/`FileReadDiff` providers, `tool.FileReader` (commit mode, pinned ref), `session.SessionHistory`, the existing secret-path and provider-directory predicates, and `tool.Registry.SetManagedContextExclusions`.

## 3. `SetManagedContextExclusions` — reuse findings

Read at `5da4f4f9` (`internal/tool/managed_context.go`) and exercised:

| Question | Answer |
|---|---|
| Which exclusions are enforced centrally | `FileReadProvider`, `CodeSearchProvider`, `FileFindProvider` — each provider's `FileReader` **and** both `CodeAccess` readers (`newReader`, `oldReader`) receive the same exclusion map |
| Secret-like paths | Yes, `allowsPath` applies `allowlist.IsSecretPath` once the map is non-nil |
| Path traversal | Yes: `..`, `../` prefixes and absolute paths are rejected |
| Old/new comparison readers | Configured by the mechanism, but **not exercised in P1** — the spike registers no `CodeAccess`, so no provider performs two-sided reads yet |
| Can a search still discover unauthorized files | Not in output: `git grep` runs repository-wide but every hit passes `allowsPath` before rendering; an excluded file's excerpt and filename never reach the model |
| Must it run before `Freeze()` | Yes — it panics afterwards by design. The spike installs, then freezes |
| Is repeated configuration safe | Yes before freeze; it re-assigns the same map |
| Appropriate outside managed OCR | Yes for hard exclusions, **not** as an allowlist |
| Is additional path authorization needed | Yes, and it is supplied by the inventory |

The mechanism rejects only *listed* paths; anything unlisted stays readable. The spike therefore passes **the complement of the authorized set within the tracked file list**, which turns the exclusion mechanism into an allowlist without touching `internal/tool`: the intersection "hard exclusions ∩ candidate authorization" is the installed set. The pre-dispatch gate (`Inventory.Allows`) is a second, independent check so an out-of-scope path is refused before any provider runs, not filtered after a read. `FileReadDiff` is outside the mechanism, so its `DiffMap` is built from authorized paths only — it is unconstructible for an unauthorized file rather than merely filtered.

## 4. Gates

All gates were proven by executing the real `llmloop` and the real providers over real temporary Git repositories.

| Gate | Verdict | Evidence |
|---|---|---|
| G1 native loop reuse | **PASS** | `TestG1NativeLoopReuseAndCompletion`: hidden command registers and runs through `llmloop.Run`; 3 requests, 3 main-task records in the real session, 1 finding; every replayed tool message is status-headed and inside the byte limit. Also run end to end from the built binary: `REQUIREMENTS_STATUS: completed`, `requests: 3/4`, candidate `cand-f5a375e54ca360cf040d5407` |
| G2 authorized source access | **PASS** | 12 cases: authorized read complete; tracked-but-unauthorized, parent traversal, dot-slash traversal, absolute POSIX/Windows paths, empty path and NUL byte all refused with no content leaked; secret-like path `excluded`; `file_find` lists only authorized paths; empty-pattern repository-wide `code_search` returns nothing from outside the inventory and says so; a `file_patterns` aimed outside the inventory is refused; diff access refused/missing correctly; symlink read returns the link target, not its target's content; a renamed-away path fails inventory construction; a deleted source reads `missing`, never stale content |
| G3 immutable applicability | **PASS** | Mismatched candidate → `ErrStaleCandidate`; changed object id or deleted path → `ErrStaleSource`; unknown observation, citation outside the observed window, observation of another path, unknown requirement, unauthorized evidence → rejected; duplicate finding → `ErrDuplicateFinding`; a finding recomputed over changed source gets a different identity |
| G4 incremental persistence | **PASS** | The scripted transport reads the store **from disk** when request 3 is dispatched and finds exactly 1 accepted finding; a later provider failure leaves that finding intact |
| G5 partial termination and budget | **PASS** | `MaxRequests=4` produces exactly 4 dispatches (3 investigation + 1 reserved final), status `partial`, finding retained, one unresolved requirement with a reason; malformed final submission → `partial`, not `completed`; failed final submission still consumes its attempt (`requests=4`) and returns an error with the finding intact; no findings → no fabricated success; the admission counter refuses the (N+1)th request before it reaches the transport; cancellation dispatches nothing |
| G6 ordinary OCR regression | **PASS** | Full suite before and after: package verdicts identical except the new `internal/requirementstask` package. 25 packages `ok`; the same 3 packages fail before and after (`internal/diff`, `internal/llm`, `internal/tool`) for pre-existing Windows-only reasons (POSIX file-mode assertions, a reserved filename in a managed-context fixture) |
| G7 upstream isolation | **PASS** | `git diff --stat` = `cmd/opencodereview/root.go | 1 +`; `git diff --name-only internal/llmloop internal/behaviortask internal/tool` is empty; `go.mod`/`go.sum` unchanged; no new dependency |
| G8 bounded tool output | **PASS** | 256 KiB source → `truncated` at ≤8,192 bytes; 150 matching files → `truncated`, provider note preserved, never read as "no matches"; exact-limit body stays `complete`, one byte over becomes `truncated`; multibyte cut stays valid UTF-8; error results bounded and typed |

### Request accounting

`MaxRounds` is not the ceiling: the loop adds a grace request and compression can add more. The spike therefore reserves the final slot structurally (`MaxRounds = MaxRequests - 1`) **and** wraps the client in a single admission counter that counts every outbound request — investigation, compression, final submission — and refuses the first one past the ceiling before it reaches the transport. A successful final submission delivered only after the budget was spent is reported as `partial` with `budget_exhausted: true`; `completed` requires the investigation to finish within budget. Compression is classified and counted but not triggered by the spike's small prompts.

## 5. Verification commands

```bash
export PATH=<toolchain>/go/bin:$PATH GOPATH=<dir>/gopath \
       GOMODCACHE=<dir>/gopath/pkg/mod GOCACHE=<dir>/gocache GOTOOLCHAIN=local

go build ./...                                   # clean, go.mod/go.sum unchanged
go test -count=1 ./internal/requirementstask/    # ok — 44 test cases, all PASS
go test -count=1 ./...                           # package verdicts identical to baseline
go vet ./internal/requirementstask/ ./cmd/opencodereview/   # clean
gofmt -l internal/requirementstask cmd/opencodereview       # empty
git diff --check                                 # clean

<binary> requirements --repo . --head HEAD \
  --candidate internal/tool/file_read.go \
  --requirement 'r1=file_read bounds one result to 256 KiB' \
  --max-requests 4 --offline-fake --out <dir>
```

`--offline-fake` is required: without it the command refuses to run, so no P1 path can reach a provider.

## 6. Known limitations

1. **`-race` was not run**: the host has no C compiler, and `-race` requires cgo. Concurrency-sensitive code (the shared finding store, the observation log, the counter) is mutex-guarded but unraced here. Re-run with cgo available before trusting the concurrency claims.
2. **Two-sided `CodeAccess` is configured but unexercised**: P1 registers no comparison access, so old/new reader enforcement is source-established, not test-proven.
3. **Allowlist-by-complement** works because the inventory is drawn from the tracked set of one revision. On a very large repository the exclusion list is large; a first-class allowlist in `internal/tool` would be the durable fix and is a shared change P1 was not allowed to make.
4. **Diff text is caller-supplied** in this spike (restricted at construction); it is not parsed from git by the task itself.
5. **No managed mode, no quota service, no ReviewRouter publication, no billing** — deliberately out of scope; the command is hidden and has no stable contract.
6. **A scripted offline transport ships in the binary**, behind a hidden flag and a hard requirement, so the loop can be exercised without a provider. It performs no I/O.
7. **Three pre-existing Windows-only test failures** remain in the parent; they are unrelated to this change and unchanged by it.
8. **Compression is counted but never triggered**, so its interaction with the ceiling is reasoned and unit-tested by classification, not by a live compression request.
9. **Size**: 1,442 implementation lines versus the 880–1,180 estimate.

## 7. Recommendation

**GO to P2**, with the first bounded action being the fixture/oracle work for the offline comparator: build the model-free scenario set (controls, negatives, boundaries, worker re-entry, missing evidence, ambiguity, held-out scenario) against this task's result and finding schemas, and add the cgo-enabled race run. Do not start live inference: that still needs the separate P3 authorization and the reconciled budget.

If the P2 fixtures show the exclusion-complement inventory is unwieldy at repository scale, the smallest credible alternative is a one-field allowlist threaded through the existing `FileReader` alongside `managedExcluded` (estimate: ~15 lines in `internal/tool`, no behaviour change when unset) — that would exceed the P1 shared-delta boundary, so it is a P2 decision, not something implemented here.
