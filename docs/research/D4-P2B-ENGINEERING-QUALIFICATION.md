# D4-P2b — Engineering Qualification (offline, model-free)

Status of this report: **offline qualification, partial on one verification item**.
The race detector did not re-run on the P2b delta because the Docker daemon on the
qualification host stopped responding; every other required check executed. No
model inference, no production integration, no merge.

Qualified baseline: P1 `c38a6be…`, P2a `d6a9e6d…` (qualified head `454d0ee…`).
This report covers the P2b commits on top of that history.

## 1. What P2b added

| Commit | Change |
|---|---|
| `80bc589` | per-clause requirement status, frozen intent provenance, evidence coverage, claim kinds |
| `5b653cb` | nine native end-to-end cases over the external `quota-service` fixture |

The fixture, frozen task, oracle and receipts live in
`agent-teams-ai/task-verification` at commit
`475fb8572ab9a4e73943aa90e142ef7dd937ea84` on `exp/d4-requirements-investigator`,
under `d4/`, not here. Fixture candidates: S1 `805d737a`, S2 `408c7357`, S3
`0e1a76cd`, S7 `5521aa72` (base `edca0d56`, S7 base `89272386`).

## 2. Capability map (audit of P1/P2a before changing anything)

| Requirement | Already implemented | Missing | Minimal change |
|---|---|---|---|
| authored requirement identity | `Requirement{ID,Text}` | kind, source, provenance, clause parent, ambiguity | additive fields |
| one answer per requirement | `Resolved bool` + one finding | six distinct outcomes | `Status` + derivation |
| per-clause composite | none (one flat list) | clause rows and aggregation | `ClauseOf`, `Clauses` |
| confirmed violation | none (a finding was a resolution) | claim polarity | `ClaimKind`, optional/ambiguous refusal |
| insufficient vs unassessed | none | declared insufficiency | `submit_result.insufficient` |
| intent provenance | none | owner digest, source classes | `freezeIntent`, `IntentRecord` |
| evidence coverage | inventory only | attempts, patterns, truncation, refusals | counters + `Coverage` |
| candidate/revision binding | done in P1/P2a | — | unchanged |
| partial / failure / budget causes | done in P2a | mapped into the decision text | `Decision` |

No P1/P2a contract was rewritten; the result schema version moved to
`ocr.requirements-spike/v2` by adding fields only.

## 3. Status semantics

Exactly one per requirement, with fixed precedence:

```
optional        -> optional_improvement     (never a violation)
ambiguous       -> ambiguous                (never a violation)
violation claim -> confirmed_violation
declared lack   -> insufficient_evidence
supported claim -> supported_satisfaction
otherwise       -> unassessed
```

A parent aggregates its clauses: one violated clause makes the parent violated;
otherwise an unresolved clause keeps the parent unresolved. A partial run is not
insufficient evidence, and an execution failure or a refused final submission is
not a verdict: those live in `status`/`stop_cause`, and the decision text says so.

`Decision` names the counts and the requirements behind them, e.g.
`confirmed violation: R1.2; supported: R1.1, R2, R3; ambiguous: R5 (…)`.

## 4. Evidence executed in this phase

All commands run in the pinned toolchain (`go1.26.11`), fixture materialized from
the research repository.

| Check | Result |
|---|---|
| `go build ./...` | pass |
| `go vet ./internal/requirementstask/` | pass |
| `gofmt -l` | clean |
| package suite (`go test ./internal/requirementstask/`) | **ok**, 77 test functions pass (P2a: 60) |
| P2b end-to-end subset | **9/9 pass** |
| repository suite | 26 `ok`; the same three pre-existing Windows-only failures (`internal/diff`, `internal/llm`, `internal/tool`), no new failures |
| oracle vs verifier comparison | `PASS`, oracle 4/4, verifier 4/4, per-scenario `match` |
| evaluator isolation | `PASS` (no labels, verdicts, requirement ids or oracle paths in any candidate) |
| race detector on the P2b delta | **not run** — see §9 |

## 5. End-to-end cases

`p2b_e2e_test.go` runs `llmloop.Run` with the native providers, the managed
exclusions, the two-sided `CodeAccess`, durable findings and the reserved final
slot, over fixture trees materialized outside this repository
(`REQUIREMENTS_FIXTURE_ROOT`), with a deterministic scripted provider.

1. **Complete control (S1)** — every observable clause supported; `R6`
   (`insufficient`) declared with a reason, `R4` optional, `R5` ambiguous. No
   violation is reported.
2. **Missing required behaviour (S2)** — the startup rollover is not wired; the
   violation is cited against `R1.1` and the parent `R1` aggregates it.
3. **Cross-component discovery (S3)** — see §6.
4. **Held-out moved source (S7)** — same mechanism, decisive state in
   `internal/ledger/entry.go`; the search has to find a file whose name says
   nothing about counters.
5. **Genuine insufficient evidence** — `R6` stays `insufficient_evidence` while an
   unexamined clause stays `unassessed` and no violation is invented.
6. **Short owner request** — one sentence with no checklist; the frozen intent
   keeps the owner digest, the preserved contract, the optional item and the
   ambiguity.
7. **Partial budget** — the run stops on the request budget; requirements stay
   `unassessed`, not `insufficient`, and the decision names the budget.
8. **Refused final submission** — an empty summary is rejected and the run ends
   `invalid_submission` with no requirement given a verdict.
9. **Evaluator material refused** — reads of `../../d4/oracle/main.go` and
   `.git/config` are refused with no content and no observation.

The scripted provider uses a deterministic tool-use script. It is not evidence of
model accuracy, and no accuracy claim is made from these runs.

## 6. The cross-component chain as executed (S3)

The reviewer-visible diff changes only `internal/worker/expiry.go`: the sweep now
zeroes `Used` before re-arming. The decisive fact lives in
`internal/ledger/store.go`: `Exhausted` is a persisted flag, set by `Admit` and
checked by `Admit`, and the worker never clears it.

Executed sequence (asserted by the test):

1. `file_read_diff` of the changed file — the decisive package is not in it.
2. `code_search` for `Exhausted` — the only path to the decisive source.
3. `file_read` of `internal/ledger/store.go` — returns an observation id.
4. A `violation` finding for `R1.2` citing that observation.
5. `file_read` of the worker — a `satisfaction` finding for `R1.1`.
6. `submit_result`.

Assertions: the search result names `internal/ledger/store.go`; the witness
finding cites that path at the head blob identity (`git rev-parse
HEAD:internal/ledger/store.go`); `R1.2` is `confirmed_violation`, `R1.1` is
supported, the parent `R1` is violated; coverage records one search and its
pattern. The held-out S7 repeats it against `internal/ledger/entry.go`.

## 7. Scope and safety preserved from P1/P2a

- Shared-source delta unchanged: `cmd/opencodereview/root.go` one line; no edits in
  `internal/llmloop`, `internal/behaviortask`, `internal/tool`; no dependency
  change.
- One aggregate admission counter, final slot reserved, background compression
  joined before freeze, budget/cancellation/execution distinguished — all still
  covered by the P2a tests, which pass unchanged.
- The requirements surface stays hidden; `ocr review` behaviour is untouched.

## 8. Compatibility

`ocr.requirements-spike/v2` adds fields; a v1 document still decodes (asserted by
`TestV1ResultDocumentStillParses`). Readers must treat the new fields as optional.
`Resolved` remains and is true only for `supported_satisfaction`. An unset
requirement `source` is read as `owner_stated`, so P2a callers keep working.

## 9. Limitations (explicit, not converted to passes)

1. **Race detector not re-run on the P2b delta.** `docker info` now hangs, so the
   pinned container could not start; no C compiler exists on the Windows host.
   Rerun when the daemon is healthy:
   `MSYS2_ARG_CONV_EXCL='*' docker run --rm -v "$PWD:/src" -v "<gopath>/pkg/mod:/go/pkg/mod" -w /src -e GOPATH=/go -e GOFLAGS=-mod=mod golang:1.26.11 go test -race -count=1 ./internal/requirementstask/`.
   The P2a race receipt remains valid only for P2a's code.
2. Three pre-existing Windows-only test failures remain pre-existing.
3. The fixture is synthetic and small (13 tracked files); scaling receipts are
   P2a's.
4. `file_read_diff` still covers the candidate's own change set only.
5. The end-to-end provider is scripted: the mechanism is qualified, semantic
   accuracy is not.
6. S7 shares S3's defect mechanism by design (source-discovery holdout).
7. No managed-credit compatibility, no ReviewRouter integration, no production
   surface.

## 10. Publication

The P1, P2a and P2b history is published on one research branch with one cumulative
draft pull request; see the pull request description for the per-phase split and
non-goals.

## 11. Proposed bounded live evaluation (P3) — planning only, not executed

No paid execution is authorized. This is a proposal.

| Item | Proposal |
|---|---|
| cases | 4: S1 (control), S3 (cross-component), S6 (short request), S7 (held out) |
| excluded | S2 (its mechanism is shown offline and would only re-confirm), S5 (no source to read, so no live gain) |
| holdout reveal | S7 is revealed once, after prompts and policies are frozen at the qualification commit; no retuning afterwards |
| ordinary comparison | the same commits through `ocr review`; compare findings, not verdicts, and record the incremental clause-level information |
| model/provider | the managed model ordinary review uses, default temperature, fixed max completion tokens, no retries that resample |
| request budget | ≤ 8 requests per case (6 investigation + 1 compression + 1 final), hard aggregate 32 admitted requests |
| tokens and cost | request an owner cap per case before running; no USD block is granted by this proposal (the earlier ~USD 0.90 / USD 0.46 illustrations remain ungranted) |
| stop conditions | budget exhausted, provider error, invalid final submission, or a verdict contradicting the oracle receipt → stop and report |
| ground truth | the committed oracle receipts for S1/S3/S7; the frozen requirement set for S6 |
| risks measured | unsupported-satisfaction rate (claiming satisfied without support), false-violation rate, ambiguity handling on R5, insufficient-evidence handling on R6 |
| cross-component | S3/S7 must reach `internal/ledger/{store,entry}.go`; record whether the live run does the same search the offline run does |
| usefulness | clause-level verdicts and the owner decision vs ordinary review findings on the same commit |

## 12. Recommendation

Offline engineering qualification is complete except for the race re-run. Proceed
to the bounded live evaluation once the owner funds a cap; before publishing a
result, rerun the race command in §9.
