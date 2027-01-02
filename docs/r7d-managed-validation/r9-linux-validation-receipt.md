# R9 Linux/amd64 branch validation receipt

Date: 2027-01-02 (UTC+0 local session). Workstream: TV-R86A-R9 / OpenCodeReview PR #38 (`agent-teams-ai/open-code-review`).

This receipt closes, for the publication branch itself, the limitation recorded in the original evidence: *"The publication branch has not been tested."* The historical R7D run used a different working tree (`cdc8ca9…` plus preserved local state) and Go 1.26.11; the runs below executed the exact published bytes at commit `fbc536fb502be865988de9e44e5e74a934cf881f` on the PR head.

## Input integrity

- PR head verified live with `gh pr view 38`: state `OPEN`, draft, base `main`, head `docs/r7d-managed-validation-evidence`, head OID `fbc536fb502be865988de9e44e5e74a934cf881f`, mergeable, merge state `BLOCKED` (draft/review process only; no failing checks reported).
- `SHA256SUMS` verified from repository root: all nine listed entries match byte-for-byte (five Markdown evidence files and four Go test files).
- The PR changes ten files (`+436/-253`): six files under `docs/r7d-managed-validation/` and four `internal/llm/*_test.go` files. No production resolver, CLI, dependency or CI workflow file is modified.

## Environment

- Host: Windows 10 + Docker Desktop 29.10.2, linux/amd64 engine (`x86_64/linux`), `--platform linux/amd64`.
- Image: `golang:1.26.12`, digest `sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3`. The historical `golang:1.26.11` image digest `sha256:6e59e17a20f13c102e49d82dffab66d41cffe6c266b225d82794328aea859ab5` is also present locally but was not used because the branch `go.mod` declares `go 1.26.12`.
- Container settings: source bind-mounted read-only at `/repo`; `GOTOOLCHAIN=local`, `GOENV=off`, `GOFLAGS=-mod=readonly`, `CGO_ENABLED=0`, `GOCACHE`/`GOTMPDIR` under `/tmp`, module cache in a container volume. Modules were downloaded from the public proxy during this R9 run (the historical `GOPROXY=off --network=none` replay requires the preserved read-only module cache, which was not part of this publication). No credentials, provider calls, or study snapshots were involved; this validates only the local Managed Mode admission/resolver code and its tests.

## Commands and results

1. `gofmt -l` on the four published test files: no output (clean).
2. Compile-only gate: `go test -count=1 -run '^$' ./internal/llm` → `ok … [no tests to run]`, exit 0.
3. Historical 15-name selector from `reproduction.md` (verbatim regex) with `-v`: **all 15 top-level tests PASS** including all subtests (11 `TestManagedAnthropicTerminalProof` cases, 7 `TestManagedLinuxConfigEnvelope` cases, 20 `TestResolveManagedEndpointRejects` cases, etc.); package result `ok github.com/alibaba/open-code-review/internal/llm 0.077s`, exit 0, empty stderr.
4. Expanded `go test -count=1 -v -run 'Managed' ./internal/llm`: all Managed tests PASS, including the socket-based `TestManagedAnthropicSDKDoesNotRetry` (one HTTP call on a 500, proving SDK retries are disabled), package `ok … 1.107s`.
5. Full package `go test -count=1 ./internal/llm` → `ok github.com/alibaba/open-code-review/internal/llm 8.207s`, exit 0.
6. Separate post-review confirmation run after the final review pass: compile-only exit 0; historical selector `ok … 0.021s`; full package `ok … 7.591s`; marker `POST_REVIEW_CONFIRM_OK`.

Raw transcript SHA-256 (R9 session logs, kept outside the repository):

- Initial full run transcript: `af80c92d1ddb578066619f0827f95561c340f7dab88068053c26403e487abe55`.
- Post-review confirmation transcript: `70883107cb581f170011379bb0b8fdb026a74f08cb8ea112e9d677001384d029`.

## Final review pass

- The rewrite of `managed_test.go` replaces the historical substring `wantErr` assertions with exact full-diagnostic equality and zero-endpoint assertions; the phase-history recorded defect (a privacy-path substring could satisfy a token assertion) is closed by both the exact diagnostics and `TestManagedDoublePrefixAssertionControl`. No assertion was weakened; case coverage increased (20 resolver rejection cases, 7 envelope cases, platform-specific POSIX vs Windows admission).
- Platform suffixes (`_linux_test.go`, `_windows_test.go`) provide the OS split without build tags; Windows file mode is explicitly a synthetic `0666` check, not an ACL claim, consistent with the documented limitation that native Windows ACLs and full Windows `internal/llm` qualification remain out of scope.
- The Anthropic socket test asserts exactly one attempt on a 500 with `MaxRetries=0`; this is a local test-server guarantee only and says nothing about Sub2API/gateway retries in TV-R86A route qualification.
- No defect requiring a production or test-code change was found in this pass. The only remediation is this verification receipt and its manifest entry.

## Scope unchanged

This receipt does **not** establish an ordinary end-to-end OCR run, either TV-R83 Arm A per-snapshot baseline, the Task Verification semantic backend or its bridge, live Sub2API qualification, bounded upstream-attempt/cancellation guarantees, the two-arm comparison, merge approval, or production readiness. PR #38 merge still requires the normal maintainer process and any formal maintainer approval from Ilya.
