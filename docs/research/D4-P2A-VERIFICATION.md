# D4-P2a — Verification Receipts

Environment: pinned `go1.26.11` (`GOTOOLCHAIN=local`), Windows/amd64 host, and the
`golang:1.26.11` Linux container for cgo/race work. Commands were run in the P2a
worktree `D:/Project/_d4p1/p2a` on branch
`research/d4-p2a-source-lifecycle-scale`.

## Build, static checks and hygiene

| Command | Result |
|---|---|
| `go build ./...` | exit 0, no output |
| `go vet ./...` | exit 0, no output |
| `gofmt -l internal/requirementstask cmd/opencodereview` | no files listed |
| `go mod tidy` | no change to `go.mod` / `go.sum` |
| `git diff --check` | clean |
| `bash scripts/verify-license.sh` | `All source files have valid license headers.` |
| `go run scripts/verify-english-only.go` | `No unapproved non-English text in 962 scanned source files.` |

## Package tests

`go test -count=1 ./internal/requirementstask/` → `ok … 42.894s`.

60 test functions (P1: 33). Suites added in P2a:

* `TestDisclosure…` — authorized head/base reads, secret and unauthorized
  non-disclosure, search/find scoping on both sides, old/new diff, deleted and
  renamed sources, rename out of an excluded directory, malformed identities,
  model-visible bytes.
* `TestBudget…`, `TestCompressionRefusal…`, `TestInvalidFinalSubmission…`,
  `TestMissingEvidence…`, `TestExecutionFailure…`, `TestCancellation…`,
  `TestFindingsAreDurable…`, `TestBackgroundCompressionJoinedBeforeReturn` —
  aggregate budget, reserved final slot, graceful budget stop, stop-cause
  taxonomy, persistence, cancellation, background join.
* `TestConcurrent…` — admission contention, concurrent findings, duplicate
  submissions, observation log, scoped reads and searches.
* `TestScaleExclusionComplementMeasurements` — gated by `REQUIREMENTS_SCALE=1`.

## Race detector

Container: `golang:1.26.11` (`go1.26.11 linux/amd64`), `gcc (Debian 14.2.0-19)
14.2.0`, `CGO_ENABLED=1`. See `D4-P2A-RACE-RESULT.txt` for the captured output.

```
go test -race -count=1 ./internal/requirementstask/
ok  github.com/alibaba/open-code-review/internal/requirementstask  19.198s
WARNING: DATA RACE count: 0
```

Two earlier race runs failed with a genuine race (attempt number read after
unlocking the admission mutex); it was fixed in `budgetClient.CompletionsWithCtx`
and re-run clean.

## Repository regression parity

`go test -count=1 ./...` → 26 packages `ok`, and the same three pre-existing
Windows-only failures as the P1 baseline (25 `ok` before the new package):

| Package | Failing test | Status |
|---|---|---|
| `internal/diff` | `TestReviewRouterManagedTrackedProvider` | pre-existing, unchanged |
| `internal/llm` | `TestManagedAnthropicEndpoint`, `TestResolveManagedEndpointContract`, `TestResolveManagedEndpointRejects`, `TestResolveManagedEndpointCLIAndPerms` | pre-existing, unchanged |
| `internal/tool` | `TestManagedContextTools` | pre-existing, unchanged |

`internal/llmloop`, `internal/behaviortask` and `internal/tool` were not modified;
the only shared-file delta versus the approved base is P1's single registration
line in `cmd/opencodereview/root.go`.

## Scale measurement

```
REQUIREMENTS_SCALE=1 REQUIREMENTS_SCALE_OUT=… go test -run TestScaleExclusionComplementMeasurements
ok  …  206.305s
receipt: docs/research/D4-P2A-SCALE-RECEIPT.json
```
