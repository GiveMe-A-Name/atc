---
name: deliver-task
description: Deliver an approved coding task to the main branch on GitHub. Use when the user asks to ship a change through merge, not when they only want to file a requirement, review code, or open a PR.
argument-hint: "<task description or approved issue>"
disable-model-invocation: true
---

# Deliver a coding task

Task: $ARGUMENTS

Identify the user-visible outcome. If no task was given, ask for one rather than picking an issue. Respect any stopping point the user sets: for example, "open a PR only" means no merge or post-merge cleanup.

1. **Create a worktree.** Locate the checkout for `main` with `git worktree list --porcelain` and confirm that `origin` points to the intended repository. Run `git fetch origin`, then create a new task branch in a separate worktree: `git worktree add --no-track -b "$branch" "$wt" origin/main`. Record the starting SHA, branch name, and absolute worktree path. Leave the original checkout and its changes untouched.

2. **Implement and test.** Follow `AGENTS.md` in the task worktree. Test the behavior the user will see; for code changes, run `go test ./...`. Stage only the files needed for the task, including new files. Leave out credentials and personal configuration.

3. **Get an independent review.** Give an agent that did not implement the change the original request, worktree path, and starting SHA. Ask for a read-only review of `git diff --cached "$base_sha"` against that starting SHA, along with the relevant code and tests. Ask for concrete defects or an explicit statement that there are no blockers. Verify findings, fix confirmed defects, rerun tests, and stage the fixes for another review. Do not publish without an independent verdict or while blockers remain.

4. **Commit and open the PR.** Check that no intended changes were left out, commit the reviewed staged content, and record the commit SHA. Push only the task branch. Run `gh pr create --base main --head "$branch" --title "$title" --body-file -`, passing the behavior change, review outcome, and actual test results on stdin. Save the returned PR URL. If a later fix or conflict resolution changes what will merge, repeat testing and independent review before pushing, then record the new reviewed SHA.

5. **Merge the reviewed commit.** Verify the PR repository, base branch, head branch, and head SHA. Wait for CI to pass and for the repository's required approvals. Agent review does not replace required human approval. Run `gh pr merge "$pr" --squash --match-head-commit "$sha"`, using the reviewed SHA. Substitute the repository's required merge strategy, or omit the strategy flag for a required merge queue. Do not bypass protections or pass `--delete-branch`. Use `gh pr view "$pr" --json state,headRefOid,mergeCommit` to confirm the state is `MERGED` and the head matches the reviewed SHA. A queued PR is not yet merged.

6. **Sync main and rebuild after Go changes.** Fetch again. In the clean checkout for `main`, run `git merge --ff-only origin/main`. Verify that `main` and `origin/main` point to the same SHA and that `main` contains the PR's merge commit. If the merged PR added, modified, renamed, or deleted any `.go` file, run `go build -o ./atc ./cmd/atc` from the root of that checkout to update the local executable. Report the build result or that the PR had no Go changes.

7. **Clean up.** Check that the task worktree has no changes or files to preserve, still has the task branch checked out, and that the branch still points to the merged PR's head. From outside the task worktree, run `git worktree remove "$wt"`, then `git branch -d "$branch"`. If `-d` refuses solely because a squash or rebase did not preserve the original commits, use `git branch -D "$branch"` only after all of those checks pass. Leave remote branches and other worktrees alone.

If an approval, permission, failed test, or local change blocks the next step, preserve the work and report the blocker. Do not force-push or reset the user's branch. Report the PR URL, review and test results, merge status, and verified state of local `main`, the task worktree, and the task branch. Name any step left unfinished.
