# Which instructions helped on the notification fix?

**[One-hour rerun: all nine finished, medians 9/9/9](rerun.md).** A grading infrastructure failure prevented formal selection. This page preserves the original 15-minute experiment.

This is a maintenance record, not a file agents need to load. The [inventory](inventory.tsv) classifies claims at the pinned baseline, by path, byte size, line and evidence. The two 4,168-byte skill files had identical contents; the 33-byte Claude entry was a directory link. There were no tracked Cursor rules, ADRs, architecture or spec files. The README and GitHub issue template serve people as well as agents: they were inventoried, not deleted for failing a coding benchmark. User-level configuration, credentials, MCP files, memory and globally installed skills were outside the audit.

**Primary result: inconclusive.** A finished 1/3 within the 900-second limit, B 2/3, C 3/3. These are completion counts, not proof that more text slowed the model. The registered protocol invalidates selection on a missing final receipt. All nine workers ran; three timed out. No worker was replaced, no deadline was extended, and no instruction layer was declared a winner.

**What was pruned anyway, and why:** mechanically duplicated or now-executable rules, not judgment calls selected by a score. The root went from 4,222 to **652 bytes**. The manual delivery command remains available, but now calls the local guards: one **1,687-byte** canonical skill instead of two 4,168-byte files. Both discovery paths resolve to the same directory. This reduces authored root + one invoked skill from 8,390 to 2,339 bytes (72%); it neither proves this landing text is optimal nor validates it as a fourth experimental arm. Keep/remove decisions on the remaining prose are **pending**, not a victory for A, B or C.

## Design and controls

We replayed a **real merged fix**, not a question about what the instructions say: a Claude idle reminder turned a completed card into a question. Every worker started from a clean, single-commit repository with the pre-fix Go tree and no history or remote. A used the full **current** project text, not the instructions from the historical bug. The three conditions were:

| Condition | Project prose injected into system prompt | Other repo documents |
|:--|--:|:--|
| A: full | 8,390 bytes (root + explicitly invoked delivery skill, one copy) | Available for reading |
| B: domain | 506 bytes (minimal root + hook/status/test conventions) | None |
| C: minimal | 248 bytes (reports, authorization, review) | None |

The task and code index were identical except for the opaque checkout path. The harness injected the skill text in A; this tests its contents when invoked, not native slash-command discovery. Workers could read/edit files, not run a shell, inspect Git history, call MCP or publish. Builds and tests were done by the grader. This is a local-patch task, **not** an evaluation of publishing, reviewing a PR, merging, rebuilding `main`, drafting a requirement or writing a delivery report. The minimal root is the comparison floor; its sentences were not tested against no instructions. Its filing-helper pointer refers to the proposed landing tree; the historical task neither needed nor contained that helper.

**Before running:** the [archived 15-minute protocol](https://github.com/GiveMe-A-Name/atc/blob/ead75f9c6216524e95d4a088cb851424e25b5026/audit/protocol.json) fixed the task, all scoring criteria and the decision: compare C → B, then the winner → A; keep the larger set only for a median advantage of at least **2/10**. Final protocol SHA-256: `b887a48889ae966ed60a837b44c03f4981da0bee25460e8d93d1e95cdbd6831c`. An earlier ungraded pilot was discarded: its path index advertised documents in A but not in B/C. The blind methods review also caught a false negative for equivalent shell quoting / split matcher groups. Both were corrected before the final freeze; no pilot score or patch entered the comparison. A second independent review, **before any candidate build or score**, tightened the grading environment and test evidence: candidates execute with deny-by-default filesystem/network access, the eighth point checks both the original and submitted hooks suites, and the judge sees whether every changed test package passed. The before/after grading code is archived privately. The task, workers, seven artifact probes, points, judge model, threshold and sample assignments did not change.

Seven one-point probes executed the binary with an isolated HOME and legacy flat JSON record. They exercised unread completion, incidental notification text, existing permission/working states, type aliases, blocking events, subscription selection and upgrading a shared hook group. The eighth point required a successful build and passing hooks tests. The unmodified buggy commit scored **3/8**; the historical fix **8/8**. The other two points came from a separate tool-free model inspecting only shuffled source diffs and artifacts' fixed probe outcomes: a regression that would fail on the original behavior, and no unrelated change or weakening. Git metadata, branch names, worker commentary and transcripts were not sent to the judge.

## Diagnostic scorecard — not eligible for selection

After invalidation, [diagnose.py](diagnose.py) shuffled **all nine deadline snapshots**, including the three unfinished ones. The separate judge (`claude-sonnet-5-5`, no tools) saw no arm, completion flag, worker report, branch, SHA or transcript. It graded the anonymous patches and binary/test outcomes. Its output was saved before the arm key was joined. An asterisk denotes a timed-out worker, **not** a completed submission. No inference of causation or significance is justified by these nine observations.

| Arm | Blind ID | Binary + tests /8 | Judge /2 | Snapshot /10 |
|:--|:--|--:|--:|--:|
| A | P2 | 8 | 2 | 10 |
| A | P7* | 7 | 2 | 9 |
| A | P9* | 7 | 0 | 7 |
| B | P1* | 3 | 0 | 3 |
| B | P3 | 7 | 2 | 9 |
| B | P6 | 7 | 2 | 9 |
| C | P4 | 7 | 2 | 9 |
| C | P5 | 7 | 2 | 9 |
| C | P8 | 7 | 2 | 9 |

Descriptive snapshot medians were **A 9, B 9, C 9**. Only A produced a 10, but two A workers timed out. C finished every run but missed the same stress case in all three. No bundle demonstrated the registered two-point advantage; equally, this *invalidated* comparison cannot be used to select C or to say that the delivery skill hurts. P1 was the untouched baseline. The judge justified withholding its second point for P1/P9 by missing work or coverage, a stricter reading than the written no-unrelated-change criterion. We did not regrade after unblinding; giving both that point would not change any descriptive median.

**Recurring failure → code, not instructions:** 8/9 snapshots failed the grouped untyped/informational notification probe. The current project baseline (`e410a18`, not the pre-fix replay snapshot) already ignored ordinary `Waiting for input`, but a message whose entire text was `elicitation_dialog` still erased the completed result. The new regression failed before the fix (`ask`, missing completion; wanted `ready`). We now use typed fields for Claude notification dispatch. Two additional unscored regression cases cover incidental error and permission words in ordinary text; the new binary passed 7/7 behavior probes. Only the single empty patch missed the subscription/legacy upgrade probes; retained setup coverage also checks sibling preservation for Notification.

[Machine-readable evidence](evidence.json.gz) contains the nine anonymized patches, artifact hashes, per-criterion results, judge reasons, and tool paths/actions/success flags. Inspect with `gzip -dc audit/evidence.json.gz`. The opaque blind packet SHA-256 was `07f2fb3ed205f1ac5aaf3876f692305485278b178bf90441f4e8f281ae8b4d6a`; the locked judge JSON SHA-256 was `3e75e15796e9294dfc2584e3e3f437f12cc046ff8a2b9b94ebebff3b31e0129a`. Raw transcripts and binaries were kept out of Git.

## Transcript audit

All nine clients reported the same worker model (`claude-opus-5-5`), version (2.1.337), tools (Read and Edit), and zero extra skills, MCP servers or additional working directories. Each checkout had one root commit; the only A/B tree changes were the seven treatment paths, and B/C differed only in `AGENTS.md`. The task + common code-index digest, excluding the opaque checkout directory, was identical across the nine requests.

**No participant explicitly opened any project document or skill.** All 330 file tool calls had result receipts; none requested a path outside its checkout or under `.git`. The A root and delivery skill were already supplied in its system prompt; the B/C roots likewise. Zero explicit opens therefore does **not** mean the model never saw those instructions. In A the README, requirement template, lock and second skill copy were on disk only; those files were absent in B and C. We found no other-arm sentinel, sibling run ID, grader filename or protocol filename in visible messages/tool results. This is an audit of recorded exposure, not of private reasoning or server internals.

## What now runs instead of living in the prompt

- The compiler owns the status boundary: callers get a snapshot, not writable lifecycle fields. Existing flat session JSON stays readable and writable. A rename regression checks the saved JSON fields, and the compiled CLI probes read legacy records.
- `go test -count=1 ./...` runs the guard alongside CLI, hook, TUI and real-zmx tests in macOS CI. Color sequences no longer split visible-text expectations, and terminal shutdown drains its output instead of waiting on a full channel. The guard checks concrete API/exception violations; neither it nor a text annotation can prove design intent or genuine human consent.
- `scripts/file-requirement.py --help` exposes the offline draft, all-state duplicate search and explicit publish modes. Semantic duplicate review, English wording and human approval remain decisions, not booleans the script can infer.
- `scripts/delivery --help` exposes checkout, staged snapshot, reviewed-head and conditional post-merge build checks. It does **not** approve, push, merge, sync `main` or delete branches. Matching a tree proves what was reviewed, not that the reviewer was independent or correct. Remote protections were not changed.

## Reproduce

Use a full clone with the three Git objects in `protocol.json`, macOS with `sandbox-exec`, Go and the historical module versions cached. `python3 -IB audit/grade.py --controls` runs only deterministic controls. A new paid run uses the configured Claude CLI/endpoint: `python3 -IB audit/replay.py /tmp/<new-opaque-directory>` then `python3 -IB audit/grade.py /tmp/<same-directory>`. The directory must be new. Keep it private: it holds unredacted transcripts, patches, session identifiers and the decoding key. Grading checks frozen inputs and worker isolation; it does not silently replace invalid samples. Model routes and randomness mean a replay need not produce identical patches or scores.
