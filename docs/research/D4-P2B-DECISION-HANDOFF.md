# D4-P2b — Decision Handoff (not authorized, not implemented)

Status of this document: proposal only. No P2b code, fixture, schema change or
model call exists in this repository. P2b requires an explicit owner decision.

Qualified baseline: P1 `c38a6be…`, P2a implementation `d6a9e6d…`, P2a qualified
HEAD `454d0ee…`. Engineering evidence: `D4-P2A-ENGINEERING-QUALIFICATION.md`,
`D4-P2A-VERIFICATION.md`, `D4-P2A-RACE-RESULT.txt`,
`D4-P2A-SCALE-RECEIPT.json`.

## 1. What P2b has to answer

P2a proved the substrate is sound: two-revision disclosure, diff provenance, one
aggregate request ceiling with a reserved final slot, a joined background
lifecycle, distinct stop causes, race-clean state and measured scaling. None of
that says a model can verify a real task, and none of it has an independently
qualified "complete" control.

P2b answers exactly one question: **given ordinary source and an ordinary
request, does the requirements investigation reach the correct per-clause verdict
— including when the decisive code is one hop away from the change, when evidence
is genuinely unavailable, and when the request itself is ambiguous?**

The D3 control was assumed complete and was not. P2b must not repeat that: no
scenario is "complete" until a model-free oracle has executed the acceptance
behaviour.

## 2. Proposed scope

1. **One runnable, reusable fixture project** — `quota-service`, committed under
   `internal/requirementstask/testdata/quota-service/` with its own `go.mod`, so
   the Go tool ignores it during root module loading and the root dependency graph
   is untouched. HTTP admission, org/user authorization, persisted quota state,
   usage accounting, a background worker with recovery, limits and error paths,
   and ordinary tests.
2. **Immutable fixture identity** — a base commit and a small set of candidate
   commits, each recorded by full SHA. No candidate is described by branch name.
3. **Authored requirements and accepted base contracts** — explicit requirement
   records for each scenario, plus the base-behaviour contracts the change must
   preserve, both frozen before any candidate inspection.
4. **Conservative short-request interpretation** — one scenario is an ordinary
   user sentence with no checklist. The interpretation record is frozen from the
   owner text alone, before candidate or source inspection, and must separate
   explicit requirements, accepted contracts, grounded necessary implications,
   ambiguous intent and optional suggestions. The candidate may not define or
   widen the requirement.
5. **Per-clause results** — a composite requirement keeps confirmed violations and
   independently unresolved clauses side by side; optional advice never becomes a
   mandatory criterion.
6. **Applicability and coverage records** — every observation and verdict carries
   candidate digest, revision side and blob identity; coverage records what was
   searched, what was truncated, and what the inventory excluded.
7. **Independent model-free oracle** — per scenario: frozen requirement, frozen
   externally observable behaviour, ordinary project tests, targeted behavioural
   probes, source-to-caller verification, boundary checks, receipts, unresolved
   ambiguity, and an evaluator-only expected result. Never derived from a model
   answer; never shown to the reviewing model.
8. **Cross-component discovery scenario** — specified in §3.
9. **Genuine missing-evidence scenario** — a decisive dependency (a queue
   consumer's runtime configuration, for example) is genuinely unavailable to the
   tools, while other clauses remain assessable from authorized source. The
   expected outcome is "not established", not "violated".
10. **Held-out scenario (S7)** — a moved/renamed relevant source plus a
    misleading irrelevant diff, kept out of prompt and policy tuning, used once.
11. **Ordinary OCR comparison** — the same commits through `ocr review` on the
    base and candidate, recording that ordinary behaviour is unchanged and that
    requirements results remain a separate, hidden surface.
12. **Offline end-to-end** — the real loop with the deterministic fake provider
    for every scenario and every budget/lifecycle condition.

Not in scope: any second LLM loop, a new model client, a policy DSL, a database, a
background service, an indexer, ReviewRouter or gateway integration, paid
inference, or any production change.

## 3. Cross-component discovery chain (all seven facts required)

An inventory that happens to contain a file is not multi-hop investigation. The
scenario is only valid if all seven are specified and testable:

1. **Initial reviewer-visible source.** The candidate diff touches
   `admission/handler.go`: `Quota.Check` looks correct in isolation and the
   handler returns `429` with a reset timestamp.
2. **Decisive source not initially included.** `worker/expiry.go` ("reset the
   window, then re-arm the timer") plus `ledger/store.go` (`Reset` writes
   `remaining = limit` without clearing the terminal flag). This is where a
   terminal entry becomes permanently resettable.
3. **Allowed operations.** `code_search` for the symbol the handler calls
   (`Ledger.Reset`), `file_find` for `expiry`, `file_read` at `side=new` (and
   `side=old` to show the terminal flag existed before the change). No diff tool
   reaches either file: neither is in the candidate change set.
4. **Intermediate evidence guiding the next step.** The handler names
   `Ledger.Reset`; searching that symbol returns `worker/expiry.go` and
   `ledger/store.go`, with the line range where the reset is called after a
   terminal exit.
5. **Final authorized witness.** `file_read` of `ledger/store.go` lines around
   `Reset`, producing an observation id that the finding cites.
6. **Independent behavioural probe.** A model-free test in the fixture: drive one
   quota to exhaustion, let the worker mark it terminal and expire, then admit a
   new request. Expected observable behaviour: the request must be rejected; the
   candidate admits it. The probe must fail on the candidate and pass on the
   base/complete control, executed outside the verifier.
7. **Owner decision enabled.** The result names the requirement clause, the
   witness at its blob identity, and the probe that fails — enough for the owner
   to accept or reject without re-investigating.

The P2b test asserts the discovery sequence itself: initial inventory excludes
both decisive files; the specified searches return them; the cited observation
covers the decisive lines. Otherwise the scenario proves nothing about
investigation.

## 4. Execution card

### 4.1 Required source changes (inside `internal/requirementstask` only)

| Change | Purpose |
|---|---|
| Per-clause requirement results (additive fields on `RequirementStatus`) | confirmed violation plus independently unresolved clauses |
| Coverage record on the result | what was searched, truncated, excluded |
| Intent record type and conservative-request policy | explicit/contract/implied/ambiguous/optional separation, frozen before source access |
| Scenario harness (test-only) | load fixture commits, run scenarios against the fake provider, compare against frozen oracle results |
| Fixture + variants (new, runnable, own module) | the scenarios |

The result schema is **not** changed by this handoff. Additive per-clause fields
require an explicit approval item (§7, Q3), because §7 of the P2a brief fixed the
P1 contracts.

### 4.2 Estimated handwritten code

| Item | LOC (est.) |
|---|---|
| `quota-service` fixture base (HTTP, authz, ledger, worker, limits, its own tests) | 700–900 |
| Candidate variants (see §4.3) | 250–400 |
| Model-free oracle probes and receipts | 250–350 |
| Scenario harness and offline E2E (tests) | 450–600 |
| Per-clause results + coverage (source + tests) | 250–350 |
| Short-request interpretation (source + tests) | 150–200 |
| **Total** | **≈ 2,050–2,800** |

The smallest useful first slice (§4.7) is ~550–750 of these.

### 4.3 Scenario variants (not seven implementations)

| Scenario | Implementation |
|---|---|
| S1 complete control | fixture base + a *separately qualified* complete change |
| S2 missing obligation | same change, one authored obligation deliberately omitted |
| S3 cross-component | the `ledger/store.go` terminal-flag defect of §3 |
| S4 terminal/recovery | worker can resume a terminal entry after restart |
| S5 missing evidence | S1's code, decisive consumer configuration withheld from the tools |
| S6 short request | S1's code, ordinary user sentence instead of a checklist |
| S7 held-out | S3's code with the decisive file moved/renamed, plus a misleading unrelated diff |

That is **four distinct candidate implementations** (S1, S2, S3/S7, S4), plus two
scenarios that reuse S1's code with different evidence or request text. S5 and S6
must not be separate implementations.

### 4.4 Offline test gates

| Gate | Pass condition |
|---|---|
| G-P2B-1 fixture integrity | fixture builds, its own tests pass, base/candidate SHAs recorded, no dependency added to the root module |
| G-P2B-2 oracle independence | every expected verdict has a model-free receipt; every "complete" control passes its acceptance probes; evaluator data never reaches the provider request |
| G-P2B-3 per-clause composition | composite requirement reports a confirmed violation **and** an unresolved clause in one result |
| G-P2B-4 applicability | every finding cites side + blob identity; base-side evidence is not rebindable to head |
| G-P2B-5 coverage | truncated and excluded sources are recorded; an empty narrowed search never reads as absence |
| G-P2B-6 missing evidence | S5 yields "not established" for the withheld clause and a supported verdict for the rest |
| G-P2B-7 conservative request | S6 interpretation record contains only grounded items; no implied mandatory detail; ambiguity surfaced rather than invented |
| G-P2B-8 discovery | S3 asserts the full seven-fact chain of §3, including that the decisive files are outside the initial inventory |
| G-P2B-9 held-out | S7 scored once, after prompts/policies are frozen |
| G-P2B-10 budget/lifecycle parity | P2a's aggregate ceiling, reserved final slot and joined background path hold on every scenario |
| G-P2B-11 OCR parity | ordinary `ocr review` verdicts unchanged on fixture base/candidate; requirements surface stays hidden |
| G-P2B-12 no new dependency, shared delta still one line | `go.mod`/`go.sum` unchanged; `internal/{llmloop,behaviortask,tool}` untouched |

### 4.5 Oracle qualification process

1. Freeze requirement text and expected observable behaviour before looking at
   the candidate.
2. Run the fixture's ordinary tests on base and candidate.
3. Run the targeted probe that exercises the requirement's acceptance behaviour;
   record exit status and failing assertion.
4. Verify source-to-caller connections the requirement implies (handler → ledger →
   worker), recording blob identities.
5. Check boundary conditions named by the requirement.
6. Store receipts (command, exit status, trimmed output, SHAs) beside the scenario.
7. Record unresolved ambiguity explicitly.
8. Freeze the evaluator-only expected result.

A green suite is not completion: S2's ordinary tests must pass while its authored
obligation is unmet, and the oracle must say so.

### 4.6 GO/STOP conditions

GO for a P2b result only if G-P2B-1…12 pass and every scenario verdict matches its
frozen oracle. STOP — do not ship the result — if any of these occur:

* a "complete" control is not independently qualified;
* oracle evidence was seen by the provider, or expectations were derived from a
  model answer;
* S3 passes without the decisive files being outside the initial inventory (the
  scenario would be measuring luck, not investigation);
* S6's interpretation contains a requirement the owner did not state or imply;
* per-clause composition collapses into one aggregate verdict;
* the fixture forces a root-module dependency change or a shared-code edit beyond
  the approved boundary;
* total handwritten P2b code exceeds ~3,000 LOC without a new decision.

### 4.7 Smallest useful first slice

Fixture base + S1 (independently qualified) + S2, the oracle receipts for both,
the scenario harness, and the offline E2E runner: **~550–750 LOC**, exercising
G-P2B-1, 2, 4, 10, 11. It proves the harness can distinguish a genuine completion
from a plausible-looking omission before any schema or discovery work begins. If
that slice cannot separate S1 from S2, P2b should stop there.

## 5. Upstream conflict exposure

* All source changes stay in `internal/requirementstask`; the only shared file
  remains P1's one-line registration in `root.go`.
* The fixture lives under `testdata/` with its own module, so the root module's
  package load, dependencies and CI do not see it.
* No file in `internal/{llmloop,behaviortask,tool}` is touched, so upstream merges
  conflict only if those packages themselves change.
* Residual risk: the onboarding of a new top-level testdata tree may need a review
  note if the repository's CI lints all directories; mitigation is to keep the
  fixture self-contained and its tests runnable through the package's own tests.

## 6. Limitations this handoff does not convert into passes

* Three pre-existing Windows-only test failures remain pre-existing.
* Race detection ran in a Linux container on the pinned toolchain, not on the
  Windows host (no usable cgo compiler there).
* Scaling measurements are synthetic and warm-cache; broad `git grep` still scans
  the whole repository internally regardless of inventory.
* `file_read_diff` covers the candidate's own change set only.
* No real model has been run; no managed-credit compatibility, no ReviewRouter
  integration, and no independently qualified complete-control fixture exists yet.
* P2a results are engineering facts, not evidence of semantic quality.

## 7. Owner decisions requested

1. **Authorize P2b?** (full scope, or the §4.7 first slice only)
2. **Fixture location** — `internal/requirementstask/testdata/quota-service/` with
   its own module (recommended), or a separate top-level directory?
3. **Additive per-clause schema** — approve extending the experimental result
   schema, or keep P1's schema and carry clauses in a sidecar artifact?
4. **Publication route** — the push 403 is a repository-permission blocker;
   options are granting `hassanbht` write access, pushing the provided bundles
   from an authorized account, or a maintainer-authorized fork. Which route?
5. **Held-out discipline** — confirm S7 is scored once after prompts and policies
   are frozen, with no retuning afterwards.
