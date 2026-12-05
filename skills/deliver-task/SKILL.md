---
name: deliver-task
description: Ship an explicitly requested coding task through the user's stopping point on GitHub.
argument-hint: "<task description or approved issue>"
disable-model-invocation: true
---

Task: $ARGUMENTS

Ask if the task is missing. Confirm the intended origin, fetch, and create a separate task worktree and branch at `origin/main` without disturbing the original checkout. Use `scripts/delivery start BRANCH` to record the base.

Implement and test the requested behavior (`go test ./...` for Go). Stage only intended files. Give an independent reviewer the request, worktree, base and `scripts/delivery review BRANCH BASE` output. Resolve blockers and repeat review and tests when the patch changes. Commit only the reviewed tree, then run `scripts/delivery verify-head BRANCH BASE TREE`. For follow-ups, start from the verified head.

Push only the verified task branch. Open a PR against `main` with actual tests, review verdict and behavior changes. **Stop here if asked for personal approval or no merge.**

Only for an authorized merge: verify PR repository, base, head and reviewed SHA. Wait for CI and required human approvals. Use `gh pr merge --match-head-commit SHA` with the repository's strategy or queue; never bypass protections. Confirm `MERGED` and matching head before syncing clean local `main` with `--ff-only`. Run `scripts/delivery rebuild PRE_MERGE MERGE` with the verified integration range.

Remove only the clean task worktree and its local branch at the merged PR head. Preserve anything unexpected; do not force-push, reset someone’s branch or delete remote branches. Report the PR, checks, merge status and what is left locally.
