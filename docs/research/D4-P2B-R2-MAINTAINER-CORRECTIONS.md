# D4-P2b-R2 — maintainer corrections and fail-closed qualification

This report is additive. The original P1, P2a and P2b reports are unchanged; this
document records what the maintainer review found, what was corrected, what was
retested, and what remains unproven.

- OCR branch: `exp/d4-requirements-investigator`, Draft PR
  <https://github.com/agent-teams-ai/open-code-review/pull/15>
- Research branch: `exp/d4-requirements-investigator` in
  `agent-teams-ai/task-verification`
- Scope: offline only. No paid inference, no merge, no ReviewRouter or Gateway
  integration.

The review's Go findings arrived as a written correction specification rather than
as GitHub review threads; PR #15 has zero review comments and no recorded review
decision, so this document treats the brief as the authoritative review and marks
maintainer acceptance as pending.

## 1. Issue-to-fix matrix

| # | Finding | Source | Observed before | Correction | Regression | Commit |
| - | ------- | ------ | --------------- | ---------- | ---------- | ------ |
| 2.1 | Final `insufficient` loses to an earlier satisfaction | `semantics.go` `finalizeStatuses` | `examined` was checked before the declared lack, so an accepted satisfaction overrode the submission's own conclusion | declared lack now precedes satisfaction; violation still wins over both, and accepted findings stay in `Findings` and on disk | `TestFinalInsufficiencyOverridesEarlierSatisfaction`, `TestFinalInsufficiencyDoesNotEraseAViolation`, `TestContradictoryPolarityKeepsBothFindings`, `TestDeclarationOnAnUnexaminedClauseIsInsufficient` | `e9cfd65` |
| 2.2 | Parent-level violation erased by satisfied children | `semantics.go` | a parent with clauses was settled only from its children, so a direct parent violation was dropped | the parent's own violation survives aggregation; a parent declaration of insufficiency is not hidden by a satisfied clause | `TestParentViolationSurvivesSatisfiedChildren`, `TestParentAggregatesMixedClausesWithoutHidingThem`, `TestParentViolationWithUnresolvedChildStaysViolated` | `e9cfd65` |
| 2.3 | Optional/nested clause semantics undefined | `semantics.go` `freezeIntent` | optional parents could carry mandatory clauses; nesting depth was unbounded; a parent with only optional clauses defaulted to satisfied | policy `ocr.requirements-clauses/v1`: one level, optional parent only optional clauses, unsupported combinations refused at freeze; optional clauses ignored during aggregation; a parent without mandatory clauses settles on its own evidence | `TestOptionalParentPolicy`, `TestMandatoryParentIgnoresOptionalChildWhenAggregating`, `TestParentWithOnlyOptionalClausesIsNotAutomaticallySatisfied` | `e9cfd65` |
| 3.1 | Missing `claim_kind` silently meant satisfaction | `findings.go` `Validate` | empty kind became `claim_satisfaction` for current submissions | `ErrMissingClaimKind` for new submissions, unknown kind refused; the v1 meaning is restored only when a stored record is decoded | `TestMissingClaimKindIsRejected`, `TestLegacyFindingDecodesButStaysOutOfCurrentRun` | `e9cfd65` |
| 3.2 | Run isolation | `runner.go`, `findings.go` | `Run` reported every finding in the store directory, so a reused artifact directory imported a previous run | random run id on each investigation; findings carry it; `ListRun` reports only that run; other runs' records stay on disk | `TestRunBoundaryKeepsFindingsSeparate` | `e9cfd65` |
| 4 | Requested range recorded as observed range | `tools.go` `observe` | a request for 1–100 in a three-line file made line 50 citable | the citable window is parsed from the admitted result; truncation, a gap, or a line cut mid-render ends it | `TestObservationRangeIsWhatWasDisplayed`, `TestCitationOutsideTheDisplayedWindowIsRejected`, `TestAdmissionTruncationShrinksTheCitableWindow` | `e7340c1` |
| 5 | Git path identity trimmed | `git.go` `listTrackedFiles`, `scope.go` `normalizePath` | newline-delimited `ls-tree` output was trimmed, so ` hidden.ts` became `hidden.ts` in the exclusion inventory | NUL-delimited (`-z`) listing, no trimming anywhere on the path, control characters refused before any disclosure | `TestLeadingSpaceFilenameKeepsItsIdentity`, `TestTabAndUnicodeFilenamesKeepTheirIdentity`, `TestNewlineFilenameFailsClosed` | `e7340c1` |
| 6 | Text-based finalization control | `runner.go` `requestKind` | message text containing the grace marker was classified as the final submission, so task or source text could spend the reserved slot | phase comes from the tool set the loop attaches (investigation tools / submission-only / none) | `TestPhaseIsClassifiedByToolSetNotByText`, `TestMarkerTextInTaskAndSourceCannotSpendTheReserve` | `919d6c4` |
| 7 | Cancellation and execution errors read as absence | `tools.go` `classifyError` | only human-readable text decided the status | typed causes first (`context.Canceled`, `context.DeadlineExceeded`, `*exec.ExitError`), then the reader's own absence wording, then generic failure; cancelled/timeout/execution statuses added | `TestCancelledReadIsNotMissingSource`, `TestTypedFailuresClassifyBeforeTextMatching` | `e7340c1` |
| 8 | Evaluation did not fail closed | research `scripts/compare-results.mjs` | every supplied entry matching printed `PASS`; exit status was always 0; empty requirement arrays agreed | `d4.p2b-comparison/v2`: required cases, manifest identity, completion, per-clause direction, optional/ambiguous/out-of-repo statuses, coverage, intent digest, receipt schema, required probes; non-zero exit on any gap | `check-fail-closed.mjs` (baseline, A, B, C) | research `9696721`, `9294327` |
| 9 | S2 frozen identity wrong | research `oracle/main.go` | base came from `HEAD~1`, giving `805d737a…` instead of the manifest's `edca0d56…` | `-base`/`-head` are required and verified; receipts are `d4.quota-oracle-receipt/v2`; old digests recorded | evaluator rejects a receipt whose base/head/tree differ from the manifest | research `9696721`, `2c2f4c5` |
| 10 | Startup recovery satisfied the background probe | research `oracle/main.go` | `probeExhaustThenTick` restarted the process, so the startup sweep answered a background check | in-process probe on the real clock with a 2 s window and 100 ms sweep, plus a worker-disabled negative control that must not recover | `background_sweep_recovers_in_process`, `background_recovery_requires_a_worker` (required by the evaluator) | research `9696721` |
| 11.1 | Short-request test claimed requirement inference | `p2b_e2e_test.go` | the case supplied `quotaRequirements()` and read as though it derived them | renamed to `TestP2BExternallySuppliedInterpretationIsPreservedForShortOwnerText`, with the limit stated in the comment | n/a | `893050f` |
| 11.2 | R6 labelled `owner_stated` | research task file | the frozen owner text never mentions billing | new `evaluator_supplied` source with provenance; recorded separately from the owner-derived set; never counted as mandatory | `TestEvaluatorSuppliedRequirementIsNeverOwnerStated`, E2E assertion that R6 is not in `Mandatory` | `893050f` |
| 11.3 | S3 cited the worker for a startup requirement | `p2b_e2e_test.go` | R1.1 was cited from `internal/worker/expiry.go`, which cannot establish startup ordering | the case reads `cmd/quota-service/main.go` and cites the `sweeper.Sweep` call before `net.Listen` | S3 E2E | `893050f` |
| 12 | CI skipped every fixture case | `.github/workflows/managed-ci.yml` | `TestP2B*` skipped without `REQUIREMENTS_FIXTURE_ROOT`, so the green job proved nothing | CI clones Task Verification at a pinned commit, materializes the four candidates, runs the nine cases with `-race` in qualification mode, and requires at least nine passes | `3d7e971`, `7016847` |
| intent | Interpretation could not be shown independent of the candidate | `intent_independence_test.go` | none: the freeze happened before source access but nothing tested it | one frozen owner request runs against S1 and S3; intent and requirement provenance must be byte-identical while verdicts differ | `TestIntentIsIndependentOfCandidate` | `e9cfd65` |

## 2. What reproduced before the fix

- Precedence (2.1) and parent aggregation (2.2) reproduced as unit-level status
  derivations: both are pure functions of accepted findings plus the submission's
  own declaration, so the regression tests fail against the previous order.
- Missing `claim_kind` (3.1) reproduced directly: the previous `Validate` defaulted
  an empty kind to satisfaction.
- Run isolation (3.2) reproduced by putting three findings from two runs in one
  directory: the previous `List` returned all three to both runs.
- Observed range (4) reproduced with a three-line file requested as 1–100: the
  recorded end was 100.
- Path identity (5) reproduced with a tracked ` hidden.ts`: the inventory held
  `hidden.ts`.
- Text-controlled phase (6) reproduced at the classification boundary: a request
  whose messages contained the grace marker was classified `final_submission`
  regardless of its tool set.
- All three evaluator counterexamples (8.1) were executed and, before the
  correction, produced `INCOMPLETE`/`PASS` with exit status 0.

## 3. Results on the corrected revisions

| Check | Command | Result |
| ----- | ------- | ------ |
| Requirements package | `go test -count=1 ./internal/requirementstask/` | `ok` (33 s) |
| Race, package | `CGO_ENABLED=1 CC=<mingw gcc 16.2.0> go test -race -count=1 ./internal/requirementstask/` | `ok` (39.7 s), no data race |
| Race, nine E2E cases | same with `REQUIREMENTS_FIXTURE_ROOT`/`_MANIFEST`/`_TASK` and `REQUIREMENTS_QUALIFICATION=1` | `ok` (44.3 s), nine cases executed |
| Full offline evaluation | `OCR_REPO=<checkout> d4/scripts/evaluate.sh <work>` | `qualification: PASS`, oracle 4/4, verifier 4/4, 0 problems |
| Fail-closed gate | `node d4/scripts/check-fail-closed.mjs …` | baseline 0, A 1, B 1, C 1 — `PASS` |
| Format / vet / build | `gofmt -l`, `go vet ./internal/requirementstask/`, `go build ./...` | clean |
| Repository suite | `go test -count=1 ./...` | 26 packages `ok`; the three pre-existing Windows-only failures (`internal/diff`, `internal/llm`, `internal/tool`) unchanged |
| CI, fixture-backed | run [46250418100](https://github.com/agent-teams-ai/open-code-review/actions/runs/46250418100), head `1bb603e` | `success`; the qualification step materialized S1/S2/S3/S7 at `d985089` and ran all nine `TestP2B*` cases under `-race`, then ran the comparator's fail-closed and uncertainty checks |

Correction: an earlier revision of this table credited the qualification step with
"ten" `TestP2B` passes, and cited run `46247885993` on `7016847`. The tenth line
was the shell guard echoed into the captured log; the step defines nine cases and
nine passed. The row above now cites the run that also exercises the comparator
gate on the current pin.

CI initially failed for two reasons that the local runs could not see, and both
were fixed rather than muted: the English-only source check rejected the Unicode
path fixture (now marked with its reason), and the check and the validator
disagreed about a tab in a filename (a tab stays inside one line, so it is now
kept; only line breaks and NUL are refused). A third failure was environmental:
the research repository had no executable bit on `materialize.sh`, so CI could not
run it from a fresh clone; the mode is fixed in the research repository and the
step invokes it with `bash`.

Race environment: the pinned Docker image from P2a was unavailable (the daemon
stopped answering; `docker ps` timed out, and the only WSL distribution is the
Docker one, which has no shell). Rather than change machine configuration, a
portable MinGW-w64 gcc 16.2.0 was unpacked under the work area and used as `CC`
with the same Go 1.26.11 toolchain. Go version and `CGO_ENABLED=1` are therefore
unchanged; only the C compiler differs from the P2a container, which matters for
the race runtime build, not for the Go semantics under test.

## 4. Owner-intent independence

`freezeIntent` runs before the candidate is resolved and before any source is
read. `TestIntentIsIndependentOfCandidate` runs one owner request against the
complete candidate and the defective one with the same tool script; the intent
record (owner digest, mandatory, preserved, implied, optional, ambiguous, clauses)
and every requirement's identity/provenance must be identical, while R1.2 differs
in status. `TestEvaluatorSuppliedRequirementIsNeverOwnerStated` keeps evaluator
material out of the owner-derived set.

What this still does not prove: the requirement set is caller-supplied. This phase
verifies that a frozen interpretation cannot be reshaped by a candidate; it does
not verify that a model would derive the same requirements from the owner text.

## 5. S7 holdout qualification

S7 is a source-discovery case, not an unseen holdout. Precisely:

- It was **not** held out from prompt development or tool-policy tuning: its
  source is published and the deterministic harness exercises it.
- It **was** held out from the offline oracle construction in the sense that its
  decisive source was moved to a second commit, so a run that only reads the
  changed worker cannot find it; the oracle derives behaviour from HTTP, not from
  that layout.
- No real-model inference has ever run on it.

What it tests: whether a multi-commit candidate whose decisive behaviour lives in
an untouched package can still be reached through search. What is already
exposed: the mechanism (S3's), the moved file, and the expectation that the run
reports a confirmed violation of R1.2.

If a genuinely unseen live holdout is wanted, the bounded way to get it is a new
variant frozen before the run, with its patch, oracle receipt and expectation
committed and then not exercised locally. That needs owner approval; this phase
created no additional fixture.

## 6. Known limitations

- No model ran. These are substrate, semantics and ground-truth qualifications.
- The three pre-existing Windows-only failures (`internal/diff`, `internal/llm`,
  `internal/tool`) are unchanged and unrelated; they are reported separately, not
  as new regressions.
- Each E2E case is a focused scripted discovery; the evaluator requires it to
  settle only the clauses listed in its `assessed` set. Full per-candidate truth
  remains the oracle's.
- S7 shares S3's mechanism: it is a source-discovery case, not an independent
  defect. It is not an unseen holdout for a future live run — its source is
  published and it was used during offline harness development. A genuinely unseen
  live case would need a new variant frozen before the run.
- The race detector ran on Windows with MinGW, not in the P2a Linux container.
- Maintainer acceptance is pending: PR #15 is still a Draft with no recorded
  review decision.

## 7. Bounded P3 proposal (planning only, not funded)

Nothing in this section was executed or approved. Pricing was refreshed on
2026-11-29 from the provider's published list (gpt-5.1: $1.25 per 1M input, $10
per 1M output, <https://developers.openai.com/api/docs/pricing>); it must be
re-checked at approval time.

- Cases: S1 (complete control), S3 (cross-component defect), S2 (missing
  functionality comparator). S7 stays out until a fresh variant is frozen.
- Model/provider: one model through the existing OCR client, no fallback model,
  no reasoning-effort escalation.
- Requests: 12 per case maximum (10 investigation, 1 compression reserve, 1 final
  submission), 36 aggregate.
- Tokens: 32k input and 2k output per request, enforced by the loop's context cap.
- Worst-case spend: 36 × 32k = 1.152M input and 36 × 2k = 72k output → $1.44 +
  $0.72 = **$2.16**, rounded up to a $3.00 ceiling including retries.
- Ground truth: the frozen oracle receipts, not the model's own report.
- Stop conditions: any request refusal, any candidate identity mismatch, a
  receipt disagreement, or spend above the ceiling ends the run and the phase.
- Still unproven offline: whether a real model finds the moved/indirect source
  within the request budget, and whether its free-text claims are as accurate as
  its verdicts.
