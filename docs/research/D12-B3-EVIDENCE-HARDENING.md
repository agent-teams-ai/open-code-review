# D12-B3 — evidence safety hardening

**Status:** implemented on `exp/d12-b2-evidence-assisted`; live qualification is
recorded in the research repository (`synthetic/runs/d12-direction-b/`).

## The defect D12-B2 left open

D12-B2 admitted a check result when the caller declared `exercises` coverage for
a requirement, and `CheckSet.Supports` accepted a passed check with that claim as
support for satisfaction. The coverage claim is supplied by the same operator who
ran the check. It is not validated against the test body, and a passing suite at
the candidate head only proves that the command exited zero.

That made this sequence sufficient for `supported_satisfaction`:

1. the operator writes `coverage: exercises` for a requirement;
2. the command exits zero;
3. the model cites the check.

No source observation of the required behaviour was required. A green suite
whose assertions never touch the requirement, a wrongly mapped coverage note, or
a test written to pass trivially could therefore complete an obligation.

## The rule now enforced

Check evidence is **corroborative**, never sufficient on its own:

- A check-cited **satisfaction** settles `supported_satisfaction` only when the
  same run also accepted a **source-cited satisfaction** for the requirement.
  The source finding is the independent reading of the behaviour; the check
  proves that the exercising command ran and passed at the same revision.
- A check-only satisfaction settles `insufficient_evidence` with the reason
  `check evidence alone cannot establish satisfaction: no source observation of
  the required behaviour was recorded for <id>`.
- A **failing exercised check** still supports `confirmed_violation` on its own:
  the failed assertion is direct evidence against the behaviour, not a missing
  observation.
- Two contradictory exercised checks still settle `insufficient_evidence` ahead
  of either claim.
- Stale revisions, foreign candidate digests, unknown statuses, counts that
  contradict the status, and unexecuted checks are refused at admission, exactly
  as before.

`Supports` remains a structural predicate ("can this admitted check support this
claim kind"). Corroboration is a settlement rule in `finalize`, so structural
validation and semantic interpretation stay separate.

## Bounded mode

A bounded run has no source tools. Its prompt asked the model to cite a source
observation, but no observation existed, so the only admissible finding path was
check evidence — the exact path the hardening now rejects.

The bundle is now recorded as the run's source observations. `buildBundleSections`
is the single place truncation happens; `sealBundleSections` records each visible
section with the candidate head as its commit, a `bundle:<digest>` content id and
the visible line range. The rendered file header names the `observation_id` and
`lines 1-N`, so a source finding cites bytes the model was shown. Bytes beyond a
truncation marker are not citable.

## Operator-supplied text is untrusted

Check fields are now single-line and bounded at admission; a violation refuses
the whole check rather than trimming it:

| Field | Limit |
| --- | --- |
| id | 128 bytes |
| command | 512 bytes |
| environment | 256 bytes |
| provenance | 512 bytes |
| tested files | 64 entries, 256 bytes each |
| coverage notes | 32 |
| observed note | 300 bytes |
| limitations | 16 entries, 300 bytes each |

Every field collapses whitespace runs, so a command cannot introduce a line that
looks like a new `status:` or `requirement coverage:` statement. The rendered
check section is additionally cut at 65,536 bytes with an explicit marker.

## Tests

`checks_adversarial_test.go` adds deterministic regressions for: check-only
satisfaction, violation precedence, conflict precedence, optional/ambiguous
settlement, stale/foreign/missing identity, forged digest, unexecuted statuses,
truncated bundle citations, missing observations, source-plus-check corroboration,
and over-limit or multi-line operator text. The bounded AFTER test now submits
the bundle observation id for each cited file together with the exercising check.

## Launch surface

`ocr requirements --checks-file` reads the same `[]CheckEvidence` document the
engine already admits. It is a hidden experimental flag, not a production
contract, and it is the only launcher change in this stage.
