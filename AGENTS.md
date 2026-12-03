# ATC Agent Rules

Tests in this repository verify **external user-facing behavior** (CLI commands, TUI keystrokes + rendered `View()`, hook contracts, real `zmx` interaction), not internal helper functions or styling implementation details.

## Rule Table

| Rule | Enforced by |
| :--- | :--- |
| Every `*_test.go` must use a black-box external package (`package <pkg>_test`) so tests cannot reach unexported helpers, private fields, or internal render methods | Go compiler + `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Keep pure internal helpers unexported (`slugFromPrompt`, `matchAncestorPID`, `detectUpstreamError`, etc.); do not add test-only monkey-patch vars or `ForTest` exports | Go compiler (visibility) + code review |
| Do not add direct `*_test.go` files under internal plumbing packages (`internal/state`); exercise their behavior through user-facing packages (`internal/tui`, `internal/hooks`, `cmd/atc`) | `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Do not assert raw ANSI color escape codes (`48;2;`, `38;2;`, `\x1b[`) or `SetColorProfile` in `internal/tui/*_test.go`; assert visible text and state changes in `View()` | `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Exercise real zmx flows in an isolated ATC state directory | Black-box integration tests |

### Exceptions

If a temporary exception is ever required on a line in a TUI test, annotate that exact line with reason, expiry date, and human approval:

```go
// testguard:allow <reason> expires:YYYY-MM-DD approved:<human>
```
