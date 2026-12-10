# ATC Agent Rules

## Delivery Reports

Assume I haven't followed your work. Tell me in plain language how the result compares with what I asked for: what did you get done, and what's left? Tell me how you checked your work and what you found.

If you skipped an important check, a check failed, or the result depends on an assumption you haven't confirmed, name it and explain what it leaves uncertain. If you need me to make a decision, ask me directly. If one sentence is enough, use it instead of a list.

## Filing a requirement

When asked to file a requirement, turn the request into a one-line English title and fill in the [requirement template](.github/ISSUE_TEMPLATE/requirement.md) in English. A request to file is not approval to implement. Keep the decision pending unless a human explicitly approves the work; do not invent acceptance criteria to make an idea look ready.

Search existing issues first (`gh issue list --state all --search "<keywords>"`). If an issue already covers the request, return its URL. Otherwise, from this repository, pass the filled Markdown body (without front matter or template comments) on stdin to `gh issue create --title "<title>" --body-file -` and return the new issue URL. If asked only for a draft, do not publish it.

## Rule Table

Tests in this repository verify **external user-facing behavior** (CLI commands, TUI keystrokes + rendered `View()`, hook contracts, real `zmx` interaction), not internal helper functions or styling implementation details.

| Rule | Enforced by |
| :--- | :--- |
| Every `*_test.go` must use a black-box external package (`package <pkg>_test`) so tests cannot reach unexported helpers, private fields, or internal render methods | Go compiler + `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Keep pure internal helpers unexported (`titleFromPrompt`, `matchAncestorPID`, `classifyErrorReason`, etc.); do not add test-only monkey-patch vars or `ForTest` exports | Go compiler (visibility) + code review |
| Do not add direct `*_test.go` files under internal plumbing packages (`internal/state`); exercise their behavior through user-facing packages (`internal/tui`, `internal/hooks`, `cmd/atc`) | `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Do not assert raw ANSI color escape codes (`48;2;`, `38;2;`, `\x1b[`) or `SetColorProfile` in `internal/tui/*_test.go`; assert visible text and state changes in `View()` | `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Mutate session status only through `state.Session` transition methods (`SetIdle`, `SetWorking`, `SetReady`, `SetLastReply`, `SetAsk`, `SetPerm`, `SetErr`, `MarkSeen`, `ResumeIfCompleted`); never assign directly to `RawState`, `Reason`, `CompletedAt`, `SeenAfterComplete`, or `LastReply` outside `internal/state` | `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Derive agent status from lifecycle hooks. Only agy’s official, conversation-bound status-line JSON may reconcile a stale `working` card to `idle` without a completion. Never scrape terminal output (`zmx` only reports session liveness) | `internal/zmx` API surface + `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| `setup-hooks` must preserve sibling hooks/settings, quote binary paths POSIX-safely via `quoteBin`, refuse to overwrite malformed JSON, and converge idempotently | Black-box contract tests in [internal/hooks/setup_test.go](internal/hooks/setup_test.go) on `go test ./...` |
| Write temporary mockup or screenshot `*.png` / `*.gif` files to `/tmp`, not the repository (unless intentional documentation assets under `docs/`) | `TestRepoTestDiscipline` ([cmd/atc/testguard_test.go](cmd/atc/testguard_test.go)) on `go test ./...` |
| Exercise real zmx flows in an isolated ATC state directory | Black-box integration tests ([cmd/atc/session_test.go](cmd/atc/session_test.go)) |

### Exceptions

If a temporary exception is ever required on a line in a TUI test, annotate that exact line with reason, expiry date, and human approval:

```go
// testguard:allow <reason> expires:YYYY-MM-DD approved:<human>
```
