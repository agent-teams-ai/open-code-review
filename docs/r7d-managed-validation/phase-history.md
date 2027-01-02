# R7D phase history (public derivatives)

| Phase | Recorded verdict | Evidence and limits |
|---|---|---|
| W2C | `R7D_W2C_BLOCKED_BASELINE_DRIFT` | W2B evidence unavailable; neither race command ran. |
| W2C-R1 | `R7D_W2C_R1_W2B_EVIDENCE_RECOVERED` | Five reports recovered; original W2B byte identity unverified. |
| W2C-R2 | `R7D_W2C_R2_BLOCKED_NO_PREEXISTING_CGO_TOOLCHAIN` | Existing compiler discovery failed the gate; neither race command ran. |
| W2C-R3 | `R7D_W2C_R3_RACE_VALIDATION_PASS` | Both targeted observer race selectors passed; see the commands and toolchain below. |
| W2C-R4 | `R7D_W2C_R4_CLOSED_WITH_DISCLOSED_LIMITATIONS` | Independently verified targeted races; did not close the W2B byte-identity gap. |
| W3A | `R7D_W3A_READ_ONLY_DIAGNOSTIC_COMPLETE` | Four failures reached the privacy gate first: `TestManagedAnthropicEndpoint`, `TestResolveManagedEndpointContract`, `TestResolveManagedEndpointRejects`, `TestResolveManagedEndpointCLIAndPerms`. Go reported writable Windows fixtures as `0666`, defeating the tests' POSIX assumption. The old substring assertion could accept a privacy error due to path text; whether that caused the historical double-prefix pass was unverified. |
| W3B | `R7D_W3B_POLICY_AND_TEST_DESIGN_READY` | Linux/amd64 initial target. Preserve the fail-closed POSIX gate. Separate portable assertions, Linux positive/negative admission, and Windows negative admission. No Windows ACL support claim. |
| W3C | `R7D_W3C_PARTIAL_WITH_DISCLOSED_LIMITATIONS` | Four test files remediated, no resolver change. Narrow and complete Windows selections exited 0; 22 original rejection cases verified. Exact diagnostic and zero-endpoint assertions plus a negative control replaced the broad substring check. Linux was not run. |
| W3D | `R7D_W3D_FAIL` | Linux/amd64 runtime preflight passed. Targeted command exited 1: `internal/llm/managed_platform_linux_test.go:11:2: "reflect" imported and not used`. No test bodies ran; Linux Config Envelope 0/7. |
| W3D-R1 | `R7D_W3D_R1_LINUX_VALIDATION_PASS` | Same Linux selection, after deleting the single unused `reflect` import. Compile-only and targeted exit 0. Fifteen top-level passes; seven Config Envelope cases and all 29 rejection cases passed. This was a retry, not an independent implementation. |
| W3E | `R7D_W3E_INDEPENDENT_CLOSEOUT_PASS` | See [independent closeout](independent-closeout.md). |
| W3F | `R7D_W3F_OWNER_CLOSURE_REGISTERED` | See [final closure record](final-closure-record.md). |

## W2C-R3 targeted race receipts

Windows/amd64, Go 1.26.11, `CGO_ENABLED=1`, GCC 16.2.0 (MSYS2 UCRT64, target x86_64-w64-mingw32), MinGW-w64 runtime 14.0.0, GNU binutils 2.47. The local C/DWARF 5 compatibility probe exited 0 before race execution.

| Command | Historical output |
|---|---|
| `go test -race -count=1 -run '^TestRequirementsObserver' ./cmd/opencodereview` | Exit 0; `ok`, 7.325s; four matching top-level tests counted from source; empty stderr. |
| `go test -race -count=1 -run '^TestResponsesObserver' ./internal/llm` | Exit 0; `ok`, 1.222s; sixteen matching top-level tests counted from source; empty stderr. |

No race reports in these selections. These observer receipts are historical and do not establish full-suite or Managed Mode Windows qualification.
