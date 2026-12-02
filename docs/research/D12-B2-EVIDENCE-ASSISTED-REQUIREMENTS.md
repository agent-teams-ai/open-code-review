# D12-B2 — Evidence-assisted Requirements Assessment in the native investigator

**Status: `D12_B2_PARTIAL — IMPLEMENTED; LIVE_ACCESS_BLOCKED`**

This is a research implementation on a branch cut from the D4 investigator branch.
It is **not** an adopted product capability, **not** merged and **not** deployed.

| | |
| --- | --- |
| Base | `exp/d4-requirements-investigator` @ `f504f018ab842dc919ae3091650d4a924dc6f84c` |
| This branch | `exp/d12-b2-evidence-assisted` |
| Draft PR #15 | unchanged, still Draft, still at `f504f018` |
| D4 plan status | `AWAITING_ILIYA_DECISION` — unchanged |
| Ordinary `ocr review` | untouched |
| Paid inference | none; 0 requests; no tokens; no settled cost |

## 1. Authority

The newest maintainer instruction in the repository is the PR #15 comment of
2026-11-29T14:19Z (P3-P0: a loopback-only `--live` transport and
`--max-completion-tokens`). No later comment, review or commit supersedes it.
The D4 architecture decision remains `AWAITING_ILIYA_DECISION`, so this work does
not modify the investigator's existing branch, its PR or its plan. It adds one
reviewable branch on top, behind the same experimental `ocr requirements`
command surface.

## 2. What was added, and what was reused

| Need | Reused native surface | New code |
| --- | --- | --- |
| Model loop | `internal/llmloop.Runner` unchanged | none |
| Source tools and scope | `internal/tool` providers, `Inventory`, `gate` | none |
| Requirement provenance | `Requirement`, `IntentRecord`, `freezeIntent` | none |
| Durable findings | `Finding`, `FindingStore`, run ids | `EvidenceKind`, `CheckID`, `CheckDigest`, `CheckStatus` |
| Bounded admission | `Request.MaxRequests`, `budgetClient` | `Bounded` mode with a submission-only tool set |
| Verdict representation | `RequirementStatus`, `finalizeStatuses` | conflict precedence for contradictory check claims |
| Executable checks | **none existed** | `CheckEvidence`, `CheckSet`, admission, rendering |

No second model loop, retrieval engine, agent hierarchy or orchestration layer was
introduced. The bounded path is the same loop with fewer tools and a mechanically
assembled bundle.

## 3. CheckEvidence

`CheckEvidence` carries: id, command, status, exit code (with an explicit
"known" flag), passed/failed/skipped counts, source revision, candidate digest,
execution environment, tested files, per-requirement coverage notes, limitations,
provenance and a computed digest.

Statuses are `passed`, `failed`, `not_run`, `unavailable` and `execution_error`.
Admission refuses a status its counts contradict:

- `passed` requires at least one executed assertion, zero failures and a reported
  zero exit code;
- `not_run`, `unavailable` and `execution_error` may not report executed
  assertions or a successful exit code;
- `failed` requires a failing count or a non-zero exit code.

A result whose revision is not the resolved candidate head is refused with
`ErrStaleCheck`; one naming a different candidate digest is refused with
`ErrForeignCheck`. Both refusals stop the run before any model request.

## 4. Sufficiency rules

`CheckSet.Supports(checkID, requirementID, claimKind)` admits a check claim only
when all of the following hold:

| Rule | Refusal |
| --- | --- |
| The check id names an admitted check | `ErrUnknownCheck` |
| The check records `exercises` for that requirement | `ErrUnsupportedCheckClaim` |
| The check actually executed | `ErrUnsupportedCheckClaim` |
| `satisfaction` cites a passed check | `ErrUnsupportedCheckClaim` |
| `violation` cites a failed check | `ErrUnsupportedCheckClaim` |

`partial`, `none` and `unknown` coverage never support a definitive claim. This is
the rule that stops "21/21 green" from satisfying an export route that no test
exercises. A requirement with no coverage note is not supported either: the
absence of an observation is not an observation of absence.

Existing policies still apply before the evidence branch: an optional requirement
can never be violated, and an ambiguous one cannot be declared violated.

A passing exercised check and a failing exercised check that claim the same
requirement are contradictory. The requirement is then `insufficient_evidence`
with that reason, ahead of either claim. `inconclusive` remains the only status
that can name missing or conflicting evidence, and the existing submission rule
requires a reason for it.

**The validator is structural.** It proves that a cited check exists, that it ran
at the bound revision, and that its declared scope covers the requirement. It
cannot prove the check's assertions actually test the required semantics. That
distinction is preserved in the report and is not claimed away.

## 5. Bounded assessment

`Request.Bounded` runs one assessment over a mechanically assembled bundle:

- the tool set is `submit_finding` + `submit_result` (plus `declare_intent` when
  the task has no requirement set); no read, find, search or diff tool exists;
- the bundle is the admitted check section plus the diff derived by `BuildDiffs`
  from the pinned commits through the inventory gate, capped by
  `MaxBundleBytes` (default 49,152) with explicit truncation markers;
- with `MaxRequests = 2`, a model that submits in the first round uses exactly
  one request.

The bounded bundle does not replace autonomous investigation. A run launched
without `Bounded` keeps the full tool set and the existing derive-intent path.

## 6. Deterministic coverage

`checks_test.go`, `checks_bounded_test.go` and `directionb_equivalence_test.go`
cover the required cases: a green suite with an unexercised requirement; a
correct implementation whose behaviour is exercised; a relevant failing check;
zero executed tests; unavailable and execution-error results; a wrong-revision
result; a foreign candidate; missing source context; contradictory evidence;
optional and ambiguous requirements; valid and invalid citations; and the frozen
Direction B before/after shape.

The equivalence regression is versioned separately as
`d12-b2.native-equivalence/v1`. It asserts that appending check evidence does not
rewrite the source bundle and that the AFTER arm's own evidence cannot satisfy
the unexercised requirement. It does not claim byte identity with the frozen
JavaScript pilot, and passing it does not establish that a model produces better
verdicts.

## 7. Limits

1. No live model ran. No accuracy, false-completion, latency or cost claim exists.
2. One fixture family; the Direction B candidate is correlated with earlier A/B/C
   variants.
3. Check coverage is a declared observation. A check can claim `exercises` and
   still assert the wrong thing; the validator cannot detect that.
4. A check-cited finding cannot be re-verified by re-running the command, so
   freshness is proven from recorded identities, not from a fresh execution.
5. The bounded bundle is a size-capped selection, not autonomous retrieval.
6. The feature remains behind the experimental command and must not be presented
   as adopted until Iliya confirms the architecture on measured evidence.
