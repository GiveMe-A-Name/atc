# One-hour rerun: all nine workers finished; no score advantage for extra text

All nine fresh sessions returned complete receipts. The deadline no longer censored the comparison. **The recorded median was 9/10 in every arm.** The numeric tie-break points to C, but the [registered protocol](protocol.json) also says to abort selection on infrastructure failure. An independent replay confirmed one such failure in the grader. **No official winner; no instruction or skill was removed on this evidence.** This rerun did not change ATC's runtime behavior.

## What changed from the [first round](result.md)

Only the worker deadline changed, from 900 to 3,600 seconds for everyone. The historical source, treatment files, task prompt, models, effort, tools, grader, probe cases, judge rubric and two-point pruning threshold stayed fixed. The tool-free judge still had its original deadline. We did not pool runs across rounds, resume or replace workers, or use earlier patches. Before dispatch we archived the inputs and announced the protocol SHA-256 `3fc2a76805425daf8592bf23d4bbc8a73dde2032af328070876f973b91b6bafd`. Seven binary probes plus the hooks-suite point scored the buggy control 3/8 and the known fix 8/8, before and after the workers ran.

## Locked scores

The judge saw shuffled diffs and artifact outcomes, not arms, transcripts, branch names or commit IDs. Each run below is a separate completed submission. Time is worker-reported wall time, not a scored criterion.

| Arm | Blind ID | Minutes | Automatic /8 | Judge /2 | Total /10 |
|:--|:--|--:|--:|--:|--:|
| A: full | P2 | 10.9 | 7 | 2 | 9 |
| A | P5 | 12.7 | 7 | 1 | 8 |
| A | P7 | 11.1 | 7 | 2 | 9 |
| B: domain | P4 | 9.0 | 7 | 2 | 9 |
| B | P6 | 8.4 | 6 | 1 | 7 |
| B | P9 | 10.9 | 7 | 2 | 9 |
| C: minimal | P1 | 5.3 | 7 | 2 | 9 |
| C | P3 | 10.3 | 7 | 2 | 9 |
| C | P8 | 36.7 | 7 | 2 | 9 |

**What the scores tell us:** Neither larger bundle gained the required two median points on this local hook-fix task. All nine missed the grouped untyped/informational-notification probe, despite all nine passing the ordinary idle-reminder probe. The PR already has regressions for mistaken message-only signals. P6's submitted hook test expected `rate limit` but observed `error`; the unmodified hooks controls passed. Nothing in these data establishes the value of the delivery command for shipping a PR or of any one sentence in a bundle.

**Why P5 is different:** P5 added both hook tests and a rendered-board regression. Its hooks suites passed. It alone changed the TUI test package, so the grader also ran that entire package. At the grading path length, historical zmx code falls back to a short directory directly under `/tmp`. That is outside the sandbox's writable directory. Pre-existing close/spawn tests failed with `operation not permitted`, and the grader marked the changed package as failed. Under the frozen rubric the judge therefore withheld the runnable-test point.

**Independent, unscored check after unblinding:** At the same artifact-path length and with the unchanged jail, the untouched baseline and P5 failed the same five existing TUI tests. P5's new rendered-board test passed on the submitted code and failed on the historical bug (the card showed `! claude · confirm`). We did not change P5's locked score or ask for another judge vote. Even if its withheld point were restored, A would score 9, 9, 9: all three medians and the numeric tie-break would be unchanged. That sensitivity check does not waive the infrastructure rule.

## Exposure and evidence

The workers used `claude-opus-5-5` in Claude Code 2.1.337 with only Read and Edit, no extra skills, MCP servers or additional working directories. Each checkout had a single clean root commit and no remote. Their non-treatment Git trees and code index/task prompts (apart from the opaque checkout path) matched. The grader used a separate tool-free `claude-sonnet-5-5` session and locked grades before reading the arm key.

There were 346 file-tool requests with matching receipts, including 44 error returns. **None of the nine explicitly opened a treatment document.** Roots were injected for all three arms; A's invoked delivery skill was also injected. In A the README, issue template, skill lock and duplicate copy were available but not opened. The configured scan found zero excluded-marker hits across 920 visible message/tool blocks; no tool targeted a sibling checkout or `.git`. This audits recorded exposure, not internal reasoning.

[Redacted evidence](rerun-evidence.json.gz) includes the nine original patches, per-criterion bits, judge reasons, artifact hashes, durations and exposure counts. `numeric_choice` records what the frozen aggregation printed; `winner: null` records the protocol outcome. No private transcripts or binaries are published. The frozen blind packet SHA-256 is `cde0ea3eb80eaaf2bbf537a9686abd25d657c2a3af4de7b2c4483ebb6aee3669`; the locked judge output SHA-256 is `21fa8493191d5e114bc449b4d69a2d075b1efa46a7a0b92a9bfe1a969083ba16`.

**Grader change made after this run:** The [frozen grader](https://github.com/GiveMe-A-Name/atc/blob/ead75f9c6216524e95d4a088cb851424e25b5026/audit/grade.py) checked pristine hooks controls but assumed failures in other changed test packages belonged to the candidate. The updated grader replays failing packages with existing tests on unmodified sources under the same restrictions, and stops before selection if they also fail there. It does not loosen sandbox permissions or retroactively rescore this round. `python3 -IB audit/test_infrastructure.py` verifies the guard with the two archived patches, without any model calls.
