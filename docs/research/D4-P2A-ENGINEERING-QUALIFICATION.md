# D4-P2a — Offline Engineering Qualification: Source Disclosure, Lifecycle and Scale

Experimental research record. No production integration, no paid inference, no P2b
implementation, no P3.

## 1. Authorization

Iliya approved, in writing:

> I approve the bounded offline P2a scope, provisioning the isolated Go 1.26.11
> environment with the compiler required for race testing, and pushing the
> existing P1 research branch. […] This approval covers offline P2a and
> publication of the research branch. P2b scope and any paid execution remain
> separate decisions.

Additional maintainer requirements for P2a: complete source-disclosure tests
including `file_read_diff`, legitimate base/head evidence identity, reuse of the
native compression and lifecycle behaviour, one hard aggregate request limit
including finalization and auxiliary requests, concurrency and asynchronous-join
qualification, real measurements of the exclusion-complement approach, and
preservation of the full P2b objective in the handoff.

## 2. Baseline, integrity and branch state

| Item | Value |
|---|---|
| Repository | `agent-teams-ai/open-code-review` (`origin` verified) |
| Approved maintained base | `5da4f4f9f2ef08a3a9f0f77a09e7252ab3647a54` (verified ancestor of P1) |
| P1 commit | `c38a6be2587f2b45f14b66c0f4cb19497e5a4773`, tree `6ee1aaf516fcb583366ed3a58ad69f22eae54a45` |
| P1 branch | `research/d4-p1-native-requirements-spike` |
| P1 worktree | `D:/Project/_d4p1/p1`, clean, unmodified by this phase |
| P2a worktree | `D:/Project/_d4p1/p2a`, branch `research/d4-p2a-source-lifecycle-scale`, based exactly on `c38a6be` |
| P2a implementation commit | `d6a9e6dc205f18f0a6dbddc4cf85339b2a0f738d` (the branch may carry later documentation-only commits) |
| Dependency delta vs base | none (`go.mod`, `go.sum` unchanged) |
| Shared-source delta vs base | `cmd/opencodereview/root.go` +1 line (P1's command registration); `internal/llmloop`, `internal/behaviortask`, `internal/tool` untouched |
| M2 research PR #2 | `OPEN`, draft, head `996cdcb002f898a5b73ce8f9ce7931e6299b14e4` — unchanged |
| D3 research repository | unchanged worktree at `996cdcb` |

### 2.1 P1 publication: blocked by repository permissions

The authorized push was attempted and refused by GitHub:

```
remote: Permission to agent-teams-ai/open-code-review.git denied to hassanbht.
fatal: unable to access '...': The requested URL returned error: 403
```

Diagnosis: the authenticated account `hassanbht` has `{"admin":false,"maintain":false,"pull":true,"push":false,"triage":false}`
on the repository. The token itself carries `repo` scope, so this is a
collaborator-permission issue, not a credential-scope issue. `git ls-remote`
confirms no `research/*` branch exists on the remote. **P1 is therefore not
published**: the local commit is unchanged, and bundles are provided beside the
worktrees for the maintainer to push under an authorized account:

```
D:/Project/_d4p1/D4-P1-c38a6be.bundle    research/d4-p1-native-requirements-spike
D:/Project/_d4p1/D4-P2A.bundle           research/d4-p2a-source-lifecycle-scale
```

The same 403 was returned for the P2a branch. Both local branches are reviewable
with `git log`/`git diff`; publication needs an account with write access, and no
remote branch or pull request exists at the time of writing.

## 3. Source changes

All P2a code lives in `internal/requirementstask`; nothing outside it changed.

| File | Change |
|---|---|
| `diffs.go` (new) | `BuildDiffs`: candidate diffs derived from the pinned base/head commits; a rename or copy whose other side is not authorized is dropped so the diff header cannot disclose an excluded path |
| `runner.go` | two-sided `CodeAccess` wiring for `file_read`, `file_find`, `code_search`; `BuildDiffs` instead of caller-supplied diff text; `WaitBackground()` join; `StopCause` taxonomy; final-slot reservation and native budget-stop mapping in `budgetClient`; `MaxContextTokens` override |
| `scope.go` | inventory built over both revisions (`BuildInventoryAt`); exclusion complement taken over the union; `Narrower` compares against the union |
| `tools.go` | `side` parameter on the three readers, validated before dispatch; observations bound to the side's blob identity; final-submission rejection tracked |
| `evidence.go` | observation identity includes the side and is recorded per side |
| `findings.go` | findings carry `Side`; `CheckApplicable` checks head-side findings against head and base-side findings against base, and refuses to check a base finding from the head tree |
| `prompts/requirements_compression_summary.md` | **defect fix**: added the `{{summary}}` placeholder (see §5.3) |
| tests | `disclosure_test.go`, `lifecycle_test.go`, `concurrency_test.go`, `scale_test.go`; fixture and call-site updates |

Size: 2,126 non-test lines, 2,553 test lines in the package (P1: 1,442 / 1,046).
The delta is dominated by tests and by the disclosure/diff machinery the
maintainer required.

## 4. Source disclosure qualification

The native providers were inspected before testing: `FileRead`, `FileFind`,
`CodeSearch`, `FileReadDiff`, `CodeAccess`, `SetManagedContextExclusions`, and the
candidate identity path. Two properties drove the design:

* `SetManagedContextExclusions` configures both readers of a `CodeAccess`, so a
  base-side read is filtered by the same predicate as a head-side read — but only
  if the providers are actually constructed with a `CodeAccess`. P1 built them
  without one, so no two-sided reader was ever exercised. P2a wires
  `NewComparisonCodeAccess(head, base)` into all three readers.
* `FileReadDiff` is served from a caller-supplied `DiffMap` and never re-checks
  authorization per path. P1 filtered the map by authorized paths, but the diff
  text itself still came from the caller. P2a derives the map from
  `git diff base head` instead: a diff can only exist for an authorized path, at
  the two pinned revisions, with the text those commits actually contain.

### 4.1 Fixture

An immutable two-commit repository: changed file, unchanged file, renamed file,
deleted file, added file, secret-named `.env`, and an unauthorized file. Base and
head are real commits; every assertion compares against `git rev-parse`
identities rather than literals.

### 4.2 Results

| Case | Result |
|---|---|
| Authorized head read | `complete`, head content only, observation `side=new` |
| Authorized base read | `complete`, prefixed `SIDE: old` / `REVISION: <base>`, observation `side=old`, blob identity equals `base:path` |
| Base-side finding | accepted, stored with `side=old`; `CheckApplicable` against head alone **fails**, so base evidence cannot be silently rebound to head |
| Unauthorized head/base read | `unauthorized`; no path name or body in the result |
| Secret-named path | `excluded`; no name, no content |
| Search (new and old side) | never returns excluded or unauthorized matches; a narrowed empty result carries the "does not establish absence" note |
| File find | excluded and unauthorized paths absent |
| Diff, changed file | contains exactly the candidate's `-v1/+v2` hunk |
| Diff, unauthorized path | `unauthorized`, no path, no content |
| Diff, unchanged path | `missing`, not an empty success |
| Deleted file | `missing` at head, `complete` on the base side |
| Renamed file | readable on both sides at their respective paths, `missing` at the vacated path |
| Rename out of a provider directory | diff dropped entirely; no `vendor/` header leaks |
| Malformed identities | unknown side → `failed`; absolute path, escaping traversal, empty → `unauthorized`; `./x` and `svc/../svc/x` resolve to the same authorized path |
| Model-visible bytes | a full run whose script requests every forbidden input hands the model zero forbidden bytes; exactly one observation (the authorized read) is produced |

The model-visible assertion is made on the bytes of the tool-result messages the
fake provider receives, not on the executor's return value.

## 5. Compression, budget and lifecycle

### 5.1 One authoritative aggregate limit

`budgetClient` admits at most `MaxRequests` requests across investigation,
tool-follow-up, compression and the final submission. Two properties were added
in P2a:

* **A real final-slot reservation.** Non-final requests are refused once
  `used == MaxRequests-1`, so compression and investigation cannot spend the last
  admitted request. The reserve is not a guarantee of a valid submission — a
  refused or invalid final attempt still cannot complete the task — it only
  guarantees that finalization gets a chance to run.
* **Refusals are budget stops, not errors.** A refused request returns an error
  that wraps both `ErrRequestBudgetExceeded` and the native `llm.ErrTokenBudget`,
  which the loop already understands: it stops investigation cleanly and hands
  over to its grace round instead of failing the run. Findings stay on disk, the
  result is `partial`, and `budget_exhausted` is the stop cause.

Admission is atomic under a mutex. A 64-goroutine contention test with
`MaxRequests=9` admits exactly 8 investigation requests, serves exactly 8, refuses
56, and still admits the final submission in the reserved slot.

### 5.2 Stop causes are distinct

`completed`, `partial`, `budget_exhausted`, `cancelled`, `execution_failed`,
`invalid_submission`, `missing_evidence` are separate `stop_cause` values, mapped
in that order of precedence:

| Situation | Cause | Status |
|---|---|---|
| Loop finished inside budget with at least one observation | `completed` | `completed` |
| Final submission produced with no observation at all | `missing_evidence` | `partial` |
| Loop finished only after the budget was spent | `budget_exhausted` | `partial` |
| Budget refusal during investigation or compression | `budget_exhausted` | `partial` |
| Compression failed for a non-budget reason | `execution_failed` | `failed` |
| Rejected final submission (e.g. empty summary) | `invalid_submission` | `partial` |
| Repeated rounds with no usable tool call | `invalid_submission` | `partial` |
| Provider/transport error | `execution_failed` | `failed` |
| Context cancelled | `cancelled` | `cancelled` |

Every non-`completed` cause still returns the accepted findings in
`result.findings`; a preserved finding never upgrades a failure to a completed
assessment.

### 5.3 Two P1 defects found by the required tests

1. **Compression could never succeed.** The summary template
   (`prompts/requirements_compression_summary.md`) contained no `{{summary}}`
   placeholder, and `runCompression` rejects a template without one. P1 therefore
   never issued a compression request: any conversation crossing the threshold
   stopped with `StopCompression`. Fixed by adding the placeholder. This is the
   reason P1's report could not claim compression coverage.
2. **The round-based reservation was not a request reservation.** With
   `MaxRounds = MaxRequests-1`, compression requests silently consumed the slot
   the final submission needed. P2a makes the reservation an admission rule, so
   investigation is cut before the final slot is spent.

### 5.4 Asynchronous compression is joined

The unmanaged loop schedules compression in the background at the 60% soft
threshold. `Run` now calls `runner.WaitBackground()` before reading any counter or
finding, which is the loop's documented join point. The test derives the context
window from a calibration run's own token counts (so the soft-threshold branch is
selected by arithmetic, not by a fixture guess), synchronises on the compression
request itself, and asserts that:

* the background compression request completed **before** `Run` returned;
* `result.requests` equals what the transport actually served (a stale counter
  would diverge without the join);
* no request is dispatched after the result was frozen (150 ms observation
  window);
* `Run` cannot have returned before the deliberately slow compression finished.

## 6. Race detection

No usable C compiler exists on the Windows host: `gcc`, `cc`, `clang`, `zig` and
`tcc` are absent, the installed Visual Studio has no `clang.exe`/`gcc.exe`, the
WSL distribution has none, and the `golang:*-alpine` image ships without one.
MSVC cannot serve cgo. The host was left untouched: no compiler was installed and
no PATH was changed.

Instead the pinned toolchain is used inside an isolated Linux container:

| Property | Value |
|---|---|
| Image | `golang:1.26.11` (`linux/amd64`), digest `sha256:6e59e17a20f1…` |
| Go | `go1.26.11 linux/amd64` (reported by `go version` in the container) |
| Compiler | `gcc (Debian 14.2.0-19) 14.2.0` |
| cgo | `CGO_ENABLED=1` |
| Module cache | host module cache mounted read-write; checksum verification unchanged (`GOFLAGS=-mod=mod`, no `GONOSUMDB`/`GOFLAGS=-insecure`) |

```
MSYS2_ARG_CONV_EXCL='*' docker run --rm \
  -v D:/Project/_d4p1/p2a:/src -v D:/Project/_d4p1/gopath/pkg/mod:/gomodcache \
  -w /src -e GOMODCACHE=/gomodcache -e GOCACHE=/tmp/gocache \
  -e GOFLAGS=-mod=mod -e CGO_ENABLED=1 golang:1.26.11 \
  sh -c 'go test -race -count=1 ./internal/requirementstask/'
```

Result: **`ok github.com/alibaba/open-code-review/internal/requirementstask 19.198s`, `WARNING: DATA RACE` count = 0.** The detector executed the tests; a compile-only result was not accepted.

Coverage under `-race`: request admission under 64-goroutine contention,
concurrent finding acceptance across eight requirements, concurrent duplicate
submissions, concurrent observation-log writes, concurrent scoped reads,
concurrent scoped searches, cancellation, transport failure, the finalization
boundary and the background-compression join.

**One real race was found and fixed.** The refusal message read `c.tries` after
releasing the admission mutex, while other goroutines incremented it; the attempt
number is now captured under the lock before unlocking. The first two race runs
failed on this and passed afterwards — the failure is recorded rather than
suppressed because it is exactly what the detector is for.

## 7. Exclusion-complement scaling

Generated repositories with real commits, one authorized file (`svc/target.go`),
a synthetic `pkg/fNNNNN.go` body, warm OS cache, searches measured as the median
of three runs (a single cold sample was discarded after it reported a 4.5 s broad
search at 1,000 files, which is cache behaviour rather than repository size).
Receipt: `p2a-scale.json`, produced by
`REQUIREMENTS_SCALE=1 go test -run TestScaleExclusionComplementMeasurements`.

| Tracked | Excluded paths | Inventory ms | Inventory alloc | Authorized read ms | Scoped search ms | Broad search ms | Absent search ms |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 101 | 100 | 44.3 | 116 KB | 30.5 | 62.9 | 60.6 | 38.8 |
| 1,001 | 1,000 | 43.3 | 284 KB | 30.5 | 57.2 | 123.9 | 99.0 |
| 10,001 | 10,000 | 39.8 | 2.36 MB | 36.4 | 90.8 | 104.9 | 61.7 |

Output sizes are constant: 90 bytes for both finding searches, 156 bytes for the
absent search (the "not proof of absence" note), 181 bytes for an authorized read.
`narrower_than_repository` and `unauthorized_read_blocked` are true at every size.

### 7.1 What the numbers say

* **Preparation cost is flat.** Inventory construction is one `git ls-tree -r`
  subprocess plus a complement over the tracked set: ~40 ms at 100 files and
  ~40 ms at 10,000 files. The cost that grows is memory: the exclusion map holds
  one string per non-authorized path, ~236 bytes per file including the Go
  map/slice overhead (2.36 MB at 10,000 files).
* **Per-call cost is dominated by the git subprocess, not by inventory size.**
  An authorized read costs 30–36 ms at every size; a search costs 57–124 ms.
* **Broad search scans the whole repository regardless of the inventory.**
  `code_search` runs `git grep` over the tree and filters results by
  `allowsPath`; the complement cannot narrow what git reads. This is the design's
  real limit, and the reason an 8,192-byte result cap says nothing about internal
  processing. At these sizes git still scans 10,000 files in ~100 ms, so the cost
  did not become material.
* **Scoped search is genuinely narrower.** Naming the authorized path keeps the
  cost near the process-startup floor (57–91 ms), which is the tool shape the
  investigation prompt uses when it narrows deliberately.
* **Nothing about the mechanism fails at scale.** Every size kept
  `unauthorized_read_blocked=true`, identical output bytes, and a correct
  `Narrower()` verdict.

### 7.2 Shared-code recommendation

**None.** The measured costs do not justify a first-class allowlist in
`internal/tool`: preparation is flat, memory is linear and modest, per-call cost is
subprocess-bound, and the one genuine limitation (broad search reads the whole
repository internally) would remain even with an allowlist, because the filtering
happens after `git grep` returns. Reuse stands; the exclusion complement is not
materially unsafe, inefficient or hard to maintain at these sizes.

## 8. Shared-code position

No shared-code change is proposed and none was made:

* the only delta outside the package remains P1's one-line command registration;
* two-sided authorization is achieved by constructing the native `CodeAccess`,
  not by adding an allowlist to `internal/tool`;
* diff provenance is achieved by building the map from git, not by changing
  `FileReadDiff`;
* `SetManagedContextExclusions` still owns secret-path, provider-directory,
  traversal and binary-content policy.

The measurements in §7 are the evidence for or against a future allowlist
proposal; no proposal is made here.

## 9. P2b readiness

| Capability | P1 already supplies | P2a qualifies | P2b still needs |
|---|---|---|---|
| Authored requirements | explicit `Requirement{ID,Text}` list | unchanged | authoring from a short request, with provenance |
| Accepted base contracts | base revision readable as `side=old` | base/head reads both authorized, base evidence identity preserved | a contract inventory per fixture |
| Intent interpretation | — | — | conservative intent record frozen before source inspection |
| Typed results | `status` + `stop_reason` + `budget_exhausted` | seven distinct stop causes, partial/cancelled/failed separated | per-clause verdicts, not per-requirement only |
| Per-clause evidence | one finding per requirement, observation-bound | base/head side recorded and checked | multiple observations per requirement, including counter-evidence |
| Candidate/base/head applicability | candidate digest, blob identity | side-aware applicability check; base findings not rebindable | applicability rules for moved/renamed sources in a real change |
| Coverage | authorized inventory + truncation notes | narrowed-search note corrected to compare against both revisions | coverage record: what was searched, what was truncated |
| Missing evidence | `missing` status, evidence-free submission guarded | `missing_evidence` stop cause; no-evidence submission cannot complete | distinguish "not found" from "not observable" per requirement |
| Requirement ambiguity | — | — | ambiguity as a first-class result, not a failure |
| Partial results | budget stop keeps findings | graceful budget stop, final slot reserved, findings retained | per-clause partiality inside a composite requirement |
| Cross-component discovery | four native tools over the inventory | scoped search/find verified against both revisions | fixture with a decisive file outside the initial context, and a discovery sequence |
| Independent fixture oracle | — | — | `quota-service` fixture, frozen requirements, model-free probes |
| Held-out evaluation | — | — | S7 kept out of prompt and policy tuning |
| Ordinary OCR comparison | `ocr review` untouched | shared delta still 1 line | regression parity on the same commits |
| Real-model semantic qualification | — | explicitly out of scope | live cases; fake providers cannot establish model quality |

### 9.1 Future `quota-service` fixture (not created)

One reusable, runnable project, independent of the verifier. For the
cross-component scenario the fixture must specify all five facts, otherwise the
scenario proves nothing:

1. **Initially visible code**: the changed file set the investigator starts from
   (an admission handler whose quota check looks correct in isolation).
2. **Decisive code absent from that initial context**: the caller/worker/ledger
   path that makes the behaviour wrong (e.g. the worker that resets a terminal
   ledger entry).
3. **Authorized tools capable of discovering it**: `code_search` on a symbol the
   handler references, or `file_find` on a ledger file name.
4. **Discovery sequence**: the concrete tool calls and arguments that reach the
   file, with the inventory containing it.
5. **Independent behavioural observation**: the model-free probe that shows the
   re-entry defect, so the expected verdict does not depend on the model.

A relevant file existing outside the changed-file inventory is not, by itself,
proof that a model can investigate across components.

### 9.2 Grounded short-request interpretation

The distinction to preserve: explicit owner requirements, accepted base
contracts, grounded necessary implications, ambiguous intent, and optional
reviewer suggestions. Candidate code must never define or expand the requirement.
An intent record saved before findings is **not** sufficient evidence of
independence — it must be frozen from the owner text alone, before any candidate
or source inspection, and compared afterwards. That test belongs to P2b.

### 9.3 Live qualification remains separate

Offline fake-provider tests cannot establish that a real model finds the intended
defects. P2b/P3 must still cover: unsupported satisfaction, a supported missing
requirement, genuine evidence requests, composite requirements, ambiguity,
partial budget exhaustion, and complex multi-hop investigation, with the selected
live cases reconciled against the held-out S7 scenario.

## 10. Verification commands

```
go build ./...
go vet ./...
gofmt -l internal/requirementstask cmd/opencodereview
go test -count=1 ./internal/requirementstask/
go test -count=1 ./...                      # regression parity vs base
REQUIREMENTS_SCALE=1 go test -run TestScaleExclusionComplementMeasurements ./internal/requirementstask/
docker run --rm -v <worktree>:/src -w /src -e CGO_ENABLED=1 golang:1.26.11 \
  sh -c 'apk add --no-cache gcc musl-dev 2>/dev/null || true; go test -race -count=1 ./internal/requirementstask/'
```

## 11. Known limitations

* Research branch publication is blocked by repository permissions (§2.1).
* The scale fixture is synthetic; it measures the mechanism, not a real
  repository's access pattern.
* `file_read_diff` covers the candidate's own change only. Reading a diff between
  arbitrary revisions is not offered, and should not be until it can be built from
  pinned objects the same way.
* Composed tools (`ocr review`) still do not use this package; the command remains
  hidden and offline-only.
* No real model has been run against any scenario in this phase, by design.

## 12. Recommendation

P2a qualifies the engineering substrate: source disclosure across both revisions,
diff provenance, one aggregate request limit with a reserved final slot, a joined
background lifecycle, and distinct stop causes, all exercised against real git
repositories with the race detector. P2b is the right next step, starting with the
`quota-service` fixture and its model-free oracle; no shared-source change is
recommended on the current evidence.
