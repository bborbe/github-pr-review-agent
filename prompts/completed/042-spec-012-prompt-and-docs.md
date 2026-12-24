---
status: completed
spec: [012-task-file-lock-check]
summary: Added the lock-check prompt sentence (single and chunk), documented the lock check contract across docs/README, confirmed the CHANGELOG entry, and added Ginkgo coverage.
execution_id: 5a73eef5-b288-54d3-94c2-c445c69293d3-exec-042-spec-012-prompt-and-docs
dark-factory-version: dev
created: "2026-12-24T00:20:00Z"
queued: "2026-12-24T08:53:16Z"
started: "2026-12-24T09:27:38Z"
completed: "2026-12-24T09:32:08Z"
---

# Name the lock check in the review prompt and document it

<summary>
- The execution prompt tells the model that the host checks the task lock right before posting and that a lost lock means the review is not posted.
- The posting contract document records the check, its environment variables, the margin, the not-mine outcome and the check-error retry.
- The existing posting documents that say every failed run posts a failure marker are corrected for the lock-lost exception.
- The readme names the three variables and the disabled default.
- The changelog carries the entry.

</summary>

<objective>
Add the prompt sentence naming the host's lock check as the last step before the review post to the execution instructions (single and chunk), update `docs/pr-post-back.md` and `README.md`, and add the `CHANGELOG.md` `## Unreleased` entry for spec 012.
</objective>

<context>
Read these files in full before changing anything:

- `specs/in-progress/012-task-file-lock-check.md` — the approved contract: AC1-AC7, Desired Behavior 1-6.
- `pkg/prompts/execution.go` — `BuildExecutionInstructions`, `BuildChunkExecutionInstructions`, `assembleExecutionInstructions`, `verdictTranslationFooter`, `timeBudgetFooter`, `prefilledArgsHeaderTemplate`.
- `pkg/prompts/execution_test.go` — the existing prompt tests and the instruction assembly assertions.
- `pkg/lock_check.go` created by prompt 1 (exists once prompt 1 has landed) — the check client, the decorator, the retry and the log lines.
- `pkg/factory/factory.go` — `CreatePrPoster` with the lock check config from prompt 1.
- `docs/pr-post-back.md` — the posting contract document (vault-first invariant, posting contract).
- `docs/architecture.md` — § Posting Reviews Back to GitHub one-line failure-marker summary.
- `docs/dod.md` — § Review-Posting Safety failure-marker sentence.
- `README.md` — the configuration/env table.
- `CHANGELOG.md` — the release-bot convention: the bot renames `## Unreleased` to `## vX.Y.Z` and does not re-add it; create the heading when absent.

Coding-plugin guides (in-container paths):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md` — Ginkgo v2 / Gomega conventions
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-glog-guide.md` — `prefix: message key=value` log style (this repo has no `event=` tokens)
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-licensing-guide.md` — the BSD header every new file carries

Verified facts (do not re-derive):
- `assembleExecutionInstructions` builds the single and chunk prompts (`BuildExecutionInstructions` and `BuildChunkExecutionInstructions` both call it); it concatenates `header + scopePreamble + steer + securitySteer + stripped plugin + verdictTranslationFooter + timeBudgetFooter`.
- The prompt sentence must not carry any of `LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET` values; the check is a host call.
- The check contract: `LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET`; all unset → today's behaviour; any set → all required (partial fails closed); holder-side margin `lock_valid_until > now + 120 s` on the agent's own clock; "not mine" → no post, `## Review` kept in the task file, loss reported (`## Diagnostics`, `lock-check: lost ...`, result message); check-error retry with growing distance (10, 20, 40, 80, 160, 240 s; up to 10 minutes; first clear answer decides; bounded by the last known `lock_valid_until` minus 120 s and the job's own deadline).
- `docs/pr-post-back.md` is the posting contract document; `README.md` holds the configuration/env list.
</context>

<requirements>
1. **Prompt sentence in `pkg/prompts/execution.go`.** Add a constant `lockCheckFooter` (one short paragraph, appended in `assembleExecutionInstructions` after `timeBudgetFooter` so both single and chunk prompts carry it):

   > The host verifies the task's lock right before the review is posted. If the lock is no longer this run's, the review is not posted and the loss is reported.

   Do not include any environment variable value or URL. Keep the sentence in the `workflow` instruction content (the assembled string).

2. **`docs/pr-post-back.md`.** Add a section on the lock check: the three env vars (`LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET`), the disabled default (none set → today's behaviour; partial → fail closed `lock_check_config`), the holder-side margin (`lock_valid_until > now + 120 s` on the agent's own clock), the "not mine" outcome (no PR write of any kind, `## Review` kept byte-identical in the task file, loss reported through `## Diagnostics`, the `lock-check: lost task=<id> reason=<token>` log line and the result message), the check-error retry (growing distance 10, 20, 40, 80, 160, 240 s; up to 10 minutes; first clear answer decides; bounded by the last known `lock_valid_until` minus 120 s and the job's own deadline), and the secret handling (only the `X-Gateway-Secret` header; never in a prompt, log, diagnostics, error message or the Claude subprocess env). Reconcile the existing sections: the Posting Flow diagram, Failure Marker and Always-Post Review Invariant must state that a lock-lost run posts no failure marker of any kind; add `pkg/lock_check.go` to the Key Files table; update the one-line summary in `docs/architecture.md` (§ Posting Reviews Back to GitHub: "A run that ends without a posted verdict ... posts a best-effort COMMENT failure marker") to name the lock-lost exception, and the failure-marker sentence in `docs/dod.md` § Review-Posting Safety ("a failed post, a no-review skip, or a soft-budget expiry") to exclude a lock-lost post.

3. **`README.md`.** Add the three variables (`LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET`) to the configuration/env section and state that the check is disabled when none is set.

4. **`CHANGELOG.md`.** Create or extend `## Unreleased` with one bullet naming the task-file lock check (`lock` in the bullet), placed below the preamble and above the newest `## vX.Y.Z` heading (the `docs/dod.md` placement). Never add a second `## Unreleased` heading (`grep -c '^## Unreleased$' CHANGELOG.md` must print 1).

5. **Tests** — extend `pkg/prompts/execution_test.go` (Ginkgo): both `BuildExecutionInstructions` and `BuildChunkExecutionInstructions` output contains the sentence (assert a distinctive substring such as `verifies the task's lock right before the review is posted`); the prompt contains no `LOCK_CHECK_SECRET` value when one is set in the environment (set `LOCK_CHECK_SECRET` to a distinctive value with `t.Setenv`/`os.Setenv` + `defer os.Unsetenv` so it does not leak into sibling specs, and assert the assembled prompt does not contain it). Name the new Ginkgo `Describe`/`It` text with `Lock` (capital L, e.g. `Describe("Lock check footer", ...)`) so `<verification>`'s `-ginkgo.focus='Lock'` selects it.

6. Before finishing, re-run `<verification>` and walk requirements 1-5 against the diff.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass; `ROOTDIR=/workspace make precommit` must exit 0.
- The prompt sentence is the only change to the prompt content; no variable values, URLs or secrets in the prompt.
- `docs/pr-post-back.md` states the numbers exactly: margin 120 s (`2 minutes`), retry delays 10, 20, 40, 80, 160, 240 s, 10-minute cap.
- No absolute or home-relative paths in docs; repo-relative paths only.
- No new runtime dependency; Ginkgo/Gomega v2 for the test.
</constraints>

<verification>
- `ROOTDIR=/workspace make precommit` — exits 0.
- `go test ./pkg/prompts/ -v -args -ginkgo.focus='Lock' > /tmp/lockprompt.out 2>&1; grep -q 'SUCCESS!' /tmp/lockprompt.out && grep -q 'Ran [1-9]' /tmp/lockprompt.out`
- `grep -n 'lockCheckFooter' pkg/prompts/execution.go` — the constant exists and is appended in `assembleExecutionInstructions` (the test in req 5 asserts the sentence text in both builders).
- `grep -n 'LOCK_CHECK_URL' docs/pr-post-back.md README.md` — the variable is documented in both.
- `grep -n 'lock_valid_until' docs/pr-post-back.md` — the margin is documented.
- `grep -n '120 s\|2 minutes' docs/pr-post-back.md` — the margin number is stated.
- `awk '/^## Unreleased/{f=1;next} /^## v/{f=0} f && /lock/' CHANGELOG.md | grep -q .` — the changelog entry exists under `## Unreleased`.
- `test "$(grep -c '^## Unreleased$' CHANGELOG.md)" -eq 1` — exactly one `## Unreleased` heading.
</verification>
