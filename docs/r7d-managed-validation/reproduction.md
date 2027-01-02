# Historical reproduction configuration and receipts

The R7D Linux run used Go 1.26.11 (`linux/amd64`, `Linux x86_64`) with a pre-existing `golang:1.26.11` image pinned by the recorded digest `sha256:6e59e17a20f13c102e49d82dffab66d41cffe6c266b225d82794328aea859ab5`. The validation began from historical HEAD `cdc8ca923f1bb54c00de25c45b951daf8a5b880f` plus the preserved local state and test changes. The published test bytes alone do not reconstruct the complete historical dependency and observer workspace.

Use the historical authorized inputs for exact replay. The recorded container used `--pull=never --platform=linux/amd64 --network=none --read-only --cap-drop=ALL --security-opt=no-new-privileges --tmpfs /tmp:rw,exec,nosuid,nodev`, a read-only source mount at `/repo` (working directory), a read-only Go module cache at `/gomodcache`, and no credentials. Umask was `0022`; the fixtures asserted regular-file `0600` for private input and `0644` for public input. Valid and invalid public JSON were rejected before parsing. Private invalid JSON reached the parse diagnostic; private model mismatch reached the model diagnostic. Both synthetic private endpoint configurations were admitted. Windows negative admission used a writable regular fixture and observed `0666`; it did not test ACLs.

```text
GOTOOLCHAIN=local
GOENV=off
GOFLAGS=-mod=readonly -buildvcs=false
CGO_ENABLED=0
GOPROXY=off
GOSUMDB=off
GOVCS=*:off
GOWORK=off
GOTELEMETRY=off
GOMODCACHE=/gomodcache
GOCACHE=/tmp/gocache
GOTMPDIR=/tmp
HOME=/tmp
GOAUTH=off
GIT_NO_LAZY_FETCH=1
```

These are the supplied settings, not a raw environment dump. Go reported telemetry mode `local`; networking was disabled and local state ephemeral. W3D-R1 first compiled with `go test -run '^$' ./internal/llm` (exit 0; no tests to run). W3D and W3D-R1 used the same target selector:

```sh
go test -count=1 -v -run '^(TestManagedLinuxPrivateAdmission|TestManagedLinuxPublicRejection|TestManagedLinuxPrivateInvalidJSON|TestManagedLinuxCLIMismatch|TestManagedLinuxConfigEnvelope|TestResolveManagedEndpointContract|TestResolveManagedEndpointRejects|TestManagedAnthropicTerminalProof|TestManagedAnthropicEndpoint|TestManagedAnthropicBodyPolicy|TestManagedTokenNormalization|TestManagedDoublePrefixAssertionControl|TestManagedProviderMismatch|TestManagedCLIModel|TestManagedInheritedOverrides)$' ./internal/llm
```

W3D: create/start/runtime preflight/removal exit 0; targeted command exit 1 during compilation. W3D-R1: create/start/runtime gate/compile-only/targeted/removal all exit 0. Targeted Linux package time 0.051s; 15 top-level passes, no fail or skip, empty stderr. The seven envelope cases checked wrong provider, missing custom provider entry, extra custom provider, `providers`, `llm`, top-level model override, and telemetry enabled. The pre-retry Linux test file SHA-256 was `e7aa5d24929090be878725fa4fb7c65d5883f261292e47d59ebdda37b2cb7307`; after removal of only `reflect` it was `392cbf2ed5a85eae3e7b19557c72fd331374a47b73f2d6fc54ef83d79d2381b9`.

W3C Windows/amd64 (Go 1.26.11) recorded these two selectors:

```sh
go test -count=1 -v -run '^(TestManagedDoublePrefixAssertionControl|TestManagedWindowsNegativeAdmission)$' ./internal/llm
go test -count=1 -v -run '^(TestResolveManagedEndpointContract|TestResolveManagedEndpointRejects|TestManagedAnthropicTerminalProof|TestManagedAnthropicEndpoint|TestManagedAnthropicBodyPolicy|TestManagedTokenNormalization|TestManagedDoublePrefixAssertionControl|TestManagedProviderMismatch|TestManagedCLIModel|TestManagedInheritedOverrides|TestManagedWindowsNegativeAdmission)$' ./internal/llm
```

Both exited 0 with empty stderr (0.142s and 0.152s). The socket-based Anthropic SDK test is in the published file but was outside these historical selections.
