---
status: completed
approved: "2026-12-23T23:06:52Z"
generating: "2026-12-24T08:53:30Z"
prompted: "2026-12-24T08:53:30Z"
verifying: "2026-12-24T09:32:08Z"
completed: "2026-12-24T09:32:16Z"
branch: dark-factory/task-file-lock-check
task: 5a73eef5-b288-54d3-94c2-c445c69293d3
---

## Summary

- Before the host posts a review to a pull request, it checks the task's lock through the vault-api check URL supplied in the Job environment (`LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET`).
- The check passes only when the fetched lock's `lock_id` equals `LOCK_ID` and its `lock_valid_until` is more than two minutes in the future on the agent's own clock; any other answer or an expired lock fails closed, and a failed call is retried with growing distance for up to 10 minutes before giving up.
- When the check does not pass, the host posts nothing: the finished review text stays in the task file's `## Review` section, and the run reports the loss through diagnostics, a log line and its result message.
- With none of the three variables set, the agent behaves exactly as today; with any of them set, all three are required and a missing one fails closed.
- The secret is used only in the gateway header of the check request and never reaches a model prompt, the Claude subprocess environment, a log line, a diagnostics block or an error message.

## Problem

A review job can pause (a slow model call, a stuck checkout) past the end of its task-file lock, or be replaced by another executor that took the task over. When it resumes it would still post its finished review to the pull request — an outside effect performed by a worker that no longer holds the lock (design point 4 of "Lock Inside the Task File and Archive for Finished Tasks": a paused worker checks its own lock id before every outside effect and fails closed). The executor takes the lock before the Job and puts the check environment into the Job; the pr-review agent is the component that actually posts the review (`postAndRoute` in `pkg/steps_checkout_execution.go` calls `PrPoster.Post`; the other poster methods post override approvals, failure markers and dismissal comments). The check must therefore run in the host, right before the post, and fail closed.

## Goal

With the three check variables set, the host checks the task's lock right before every pull-request post and posts only when the fetched lock is this run's own and valid for at least the two-minute margin more; otherwise it posts nothing and reports the loss, leaving the finished review text in the task file. With none of the variables set, the agent behaves exactly as today.

## Non-goals

- The executor's lock take, Job deadline, annotations, release and Job environment (a separate spec in `bborbe/agent-task-executor`).
- The controller's lock use (a separate spec in `bborbe/agent-task-controller`).
- The vault-api and git-rest lock endpoints.
- The model calling the check: the check is a host call; the prompt only names it as the host's last step before the review post.
- Changing the review verdict logic, the chunking, the verifier or the routing after a successful post.

## Assumptions

- The executor sets three environment variables on the pr-reviewer Job when the lock is enabled: `LOCK_CHECK_URL` = `<VAULT_API_URL>/api/v1/tasks/<task_identifier>/lock`, `LOCK_ID` = the lock id the Job holds, and `LOCK_CHECK_SECRET` = the vault-api gateway secret (from a `secretKeyRef`, never a literal). With the lock disabled none of the three is set.
- vault-api's check is `GET <LOCK_CHECK_URL>` with `X-Gateway-Secret: <LOCK_CHECK_SECRET>` and `X-Gateway-Initator: github-pr-review-agent` (the misspelling is load-bearing), timeout 15 s (above vault-api's 10 s check timeout). It answers `200 {"task_id","path","lock_id","lock_valid_until","lock_job","status","phase","head_sha"}` from a real fetch of the served branch, or `503` on any upstream failure.
- A failed call (non-200, timeout, transport error, unparseable body — `lock_check_error`) is not a clear answer: the decorator repeats the check with growing distance — delays 10 s, 20 s, 40 s, 80 s, 160 s, 240 s (then 240 s each), no attempt starting after 10 minutes (600 s) from the first failed check (attempts at 10, 30, 70, 150, 310 and 550 s) — and only while the last known `lock_valid_until` and the job's own deadline allow it: the next attempt plus its 15 s timeout must finish before `lastKnownLockValidUntil - 120 s` (the last successful check's value in this run; no lock bound when no check has succeeded yet) and before the job's own deadline (the earlier of the post step's context deadline and the run's start + `REVIEW_MAX_DURATION`, the soft budget the agent knows below the Job's hard deadline). A clear answer is any `200` response: own lock and valid → post; another or empty `lock_id`, or an expired or unparseable `lock_valid_until` → not mine, no post, no further retry. Only when the retries are exhausted or a bound stops them without a clear answer does the check give up as `lock_check_error`.
- `S` is the 2-minute skew margin (120 s). The holder-side rule applies: the check passes only when `lock_id == LOCK_ID` and `lock_valid_until` parses as RFC3339 and `lock_valid_until > now + 120 s` on the agent's own clock (`libtime.CurrentDateTimeGetter`). A lock is treated as not this run's when `lock_id` differs or is empty, when `lock_valid_until` is unparseable or not more than `now + 120 s`, or when the call fails (non-200, timeout, transport error, unparseable body).
- The check wraps the `PrPoster` as a decorator around the concrete poster the factory builds, so every pull-request post in the review flow — `Post`, `PostLGTM`, `PostOverrideApprove`, `PostFailureMarker`, `DismissCurrentReview` — is gated by the same check. The wrap lives inside `CreatePrPoster` so both the main path and `pkg/factory/runner.go`'s `ResolvePosters` (the `cmd/run-task` path) are covered. On a failed check the decorator posts nothing and returns a non-success `PostResult` (`FailureStep: "lock_check"`, `Class: ErrorClassPermanent`, `ErrorMessage: "lock_check_lost: <reason>"`); the existing callers already handle a failed post (`postAndRoute` appends the diagnostics block, stamps the run outcome and routes `Done` + `human_review`; the failure-marker call is itself a post and is therefore also gated).
- The `## Review` section is written to the task file before `postAndRoute` runs; the check never edits it.
- The execution prompt is built by `prompts.BuildExecutionInstructions` / `prompts.BuildChunkExecutionInstructions` (through `assembleExecutionInstructions`); the check is a host call and the prompt only names it.
- The three values are read in one place — the `main.go` application fields — and passed to the factory; the factory's `env map[string]string` (`agentEnv`) that is forwarded to the Claude subprocess never carries `LOCK_CHECK_SECRET`.
- The existing posting contract is documented in `docs/pr-post-back.md`; this spec updates it.

## Acceptance Criteria

- [ ] **AC1 — A passing check posts the review exactly as today.** Evidence: with the three variables set and a test check server returning `200` with `lock_id` equal to `LOCK_ID` and `lock_valid_until` more than 120 s in the future, the review is posted exactly once (the test GitHub server records one review POST) and the run routes as today; the test check server records the request.
- [ ] **AC2 — A replaced lock or an expired lock posts nothing and reports the loss, keeping the review text.** Evidence: with the check server returning another `lock_id`, and separately returning `lock_valid_until` at or before `now + 120 s`, the test GitHub server records zero requests (no review, no failure marker), the `## Review` section in the task file is byte-identical before and after the run, a `## Diagnostics` entry names `lock_check` with the reason, a log line `lock-check: lost task=<id> reason=<token>` is emitted, and the run returns a non-posted result (`NextPhase == "human_review"`, `Message` starting `posting failed: lock_check_lost: <reason>`).
- [ ] **AC3 — A failed check is retried with growing distance for up to 10 minutes; the first clear answer decides; after the retries every gated poster method is covered.** Evidence: with an injected clock and the check server answering `503` twice and then returning the own `lock_id` with a valid `lock_valid_until`, the retries run at +10 s and +30 s and the review is posted exactly once (one GitHub POST); with the check server answering `503` once and then `200` with another `lock_id`, nothing is posted and no further check is made (the 200 is a clear answer); with the check server answering `503`/timing out/being unreachable/returning an unparseable body on every attempt, the retries run at 10, 30, 70, 150, 310 and 550 s (6 retries), stop after 10 minutes from the first failure, the test GitHub server records zero requests, and the loss is reported (`lock-check: failed task=<id> reason=<token>`, diagnostics, result message); with the last successful check's `lock_valid_until` less than 120 s plus the next delay plus the 15 s timeout away, or the job's own deadline too close, no further attempt is made; with the check failing, calls through `Post`, `PostOverrideApprove` and `DismissCurrentReview` each record zero GitHub requests (the decorator returns a failed `PostResult` for each).
- [ ] **AC4 — Default and partial configuration.** Evidence: with none of `LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET` set, the test check server records no request and the existing agent test suites pass unchanged; with any one of the three set and another empty, the test GitHub server records zero requests and the loss is reported (`lock_check_config`).
- [ ] **AC5 — The secret never reaches a model prompt, the Claude subprocess environment, or a log.** Evidence: with a distinctive `LOCK_CHECK_SECRET` value, the prompt string built for the run (execution and chunk instructions and the rendered `TASK_CONTENT`), the `env map[string]string` forwarded to the Claude subprocess, captured logs, the `## Diagnostics` block, the error message and the task file contain zero occurrences of the value; it appears only in the `X-Gateway-Secret` header of the check request recorded by the test server.
- [ ] **AC6 — The execution prompt names the host's lock check as the last step before the review post.** Evidence: `prompts.BuildExecutionInstructions` output (and the chunk variant) contains a line naming the lock check and the review post; a test asserts the sentence is present.
- [ ] **AC7 — `make precommit` exits 0; CHANGELOG and docs are updated.** Evidence: `make precommit` exits 0; `awk '/^## Unreleased/{f=1;next} /^## v/{f=0} f && /lock/' CHANGELOG.md` returns ≥ 1 line; `docs/pr-post-back.md` names `LOCK_CHECK_URL`, `LOCK_ID` and `LOCK_CHECK_SECRET`, states that the check is off when none is set, and states the holder-side margin (`lock_valid_until > now + 120 s`), the "not mine" outcome (no post, `## Review` kept, loss reported) and the check-error retry (growing distance, 10 minutes, first clear answer decides).

## Verification

### Container-executable (runs inside the YOLO container at prompt time)

- `make precommit`
- `go test ./pkg -v -ginkgo.v -ginkgo.focus 'Lock'` (assert `Ran [1-9] of`)
- `go test ./pkg/prompts -v -ginkgo.v -ginkgo.focus 'Lock'` (assert `Ran [1-9] of`)
- `go test ./pkg/githubposter -v -ginkgo.v -ginkgo.focus 'Lock'` (assert `Ran [1-9] of`)
- `go test ./pkg/factory -v -ginkgo.v -ginkgo.focus 'Lock'` (assert `Ran [1-9] of`)

## Desired Behavior

1. **Environment contract and default.** `LOCK_CHECK_URL`, `LOCK_ID` and `LOCK_CHECK_SECRET` are read once in the `main.go` application fields and passed to the factory. All three empty or unset → the check is disabled: no request is made and every post behaves exactly as today. Any one set → all three are required; a missing or empty one is a configuration error (`lock_check_config`) and fails closed: no post, the loss reported. The values are never written to the task file, the prompt or a log, and `LOCK_CHECK_SECRET` is never added to the `env map[string]string` forwarded to the Claude subprocess.
2. **Check before every pull-request post.** `CreatePrPoster` wraps the concrete poster in a decorator that, before delegating to the concrete poster, calls `GET LOCK_CHECK_URL` with the two gateway headers and a 15 s timeout. It passes when the response is `200`, `lock_id` equals `LOCK_ID`, and `lock_valid_until` parses as RFC3339 and is later than `now + 120 s` on the agent's own clock. A different or empty `lock_id` (`lock_id_mismatch`) or an expired or unparseable `lock_valid_until` (`lock_expired`) is a clear answer and fails at once. A non-200, a timeout, a transport error or an unparseable body (`lock_check_error`) is not a clear answer: the decorator repeats the check with growing distance — delays 10 s, 20 s, 40 s, 80 s, 160 s, 240 s (then 240 s each), no attempt starting after 10 minutes (600 s) from the first failed check — only while the last known `lock_valid_until` and the job's own deadline allow it (the next attempt plus its 15 s timeout before `lastKnownLockValidUntil - 120 s` and before the earlier of the post step's context deadline and the run's start + `REVIEW_MAX_DURATION`); the first clear answer (a 200) decides. Only when the retries are exhausted or a bound stops them without a clear answer does it fail as `lock_check_error`. On failure the decorator posts nothing and returns a non-success `PostResult` with `FailureStep: "lock_check"`, `Class: ErrorClassPermanent` and `ErrorMessage: "lock_check_lost: <reason>"` — never the secret.
3. **On "not mine": the review text stays, the loss is reported.** The finished review text is already in the task file's `## Review` section; the check leaves it byte-identical (never deletes or rewrites it). Nothing is posted to the pull request — not the review, not a failure marker, not a dismissal comment. The loss is reported through the existing failed-post path: a `## Diagnostics` entry naming `lock_check` and the reason, a log line `lock-check: lost task=<TASK_ID> reason=<token>` (or `lock-check: failed task=<TASK_ID> reason=<token>` for a check error), and the run's result message. The run routes `Done` + `human_review` as any failed post does.
4. **The worker prompt names the check.** The execution prompt (single and chunk variants, through `assembleExecutionInstructions`) gains one sentence naming the host's lock check as the last step before the review post: the host verifies the task lock right before posting; if the lock is no longer this run's, the review is not posted and the loss is reported. The prompt does not ask the model to call the check and carries none of the three variable values.
5. **Observability.** The agent logs `lock-check: ok task=<TASK_ID>`, `lock-check: lost task=<TASK_ID> reason=<token>` and `lock-check: failed task=<TASK_ID> reason=<token>` in the repository's `prefix: message key=value` style; no new metric is added (the log line, the `## Diagnostics` entry and the result message already report the outcome).
6. **The secret stays in the header.** `LOCK_CHECK_SECRET` is read once from the environment and used only as the `X-Gateway-Secret` header of the check request. It is never included in the prompt, the env context, the task content, the subprocess env map, a log line, a `## Diagnostics` block, an error message or the task file; the check client ensures an error string never echoes request headers.

## Constraints

- No new runtime dependency; the check client uses `net/http`.
- Errors are wrapped with `github.com/bborbe/errors`; logging uses the repository's existing `glog` style (`prefix: message key=value`); timestamps come from the injected `libtime.CurrentDateTimeGetter`.
- New unit and integration tests use Ginkgo v2 / Gomega with Counterfeiter mocks.
- With none of the three variables set, existing tests pass unchanged.
- No cluster change; the executor's Job environment is a separate spec.

## Files Touched

New files:

- `pkg/lock_check.go` — the lock check client, the `PrPoster` decorator and the live-lock predicate (`S = 2 minutes`); `pkg/lock_check_test.go`.

Modified files:

- `pkg/factory/factory.go` — `CreatePrPoster` wraps the concrete poster with the check decorator when the three values are set (covering both the main path and `pkg/factory/runner.go`'s `ResolvePosters`).
- `main.go` — the three env fields (`LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET`; the secret marked `display:"length"`), passed to the factory and never into the subprocess `env` map.
- `pkg/prompts/execution.go` — the prompt sentence naming the host's lock check as the last step before the review post (single and chunk variants via `assembleExecutionInstructions`).
- `docs/pr-post-back.md` — the lock check contract (env names, disabled default, holder-side margin, "not mine" outcome, secret handling).
- `README.md`, `CHANGELOG.md`.

Not touched: `pkg/steps_checkout_execution.go` — the decorator returns a failed `PostResult` and `postAndRoute` already appends diagnostics and routes `Done` + `human_review` on a failed post; `pkg/poster_types.go` — the decorator implements the existing `PrPoster` interface.

## Failure Modes

| Trigger | Expected behaviour | Detection | Concurrency | Recovery | Reversibility |
|---|---|---|---|---|---|
| Check passes (own lock, > `now + 120 s`) | review posted exactly once | `lock-check: ok task=<id>` | n/a | none needed | n/a |
| Another `lock_id` on the remote | no post; review text kept; loss reported | `lock-check: lost task=<id> reason=lock_id_mismatch`; diagnostics entry | another executor took the task over | the new holder's run posts the review (its `## Diagnostics` shows `outcome: success`) | reversible |
| Lock expired or unparseable `lock_valid_until` | no post; review text kept; loss reported | `lock-check: lost task=<id> reason=lock_expired` | the holder ran past its lock's margin | the new holder's run posts the review | reversible |
| Check `503`/timeout/unreachable/unparseable body | retried with growing distance (10, 20, 40, 80, 160, 240 s) up to 10 minutes; first clear answer decides; a later check returning the own lock → post once; another `lock_id` → nothing posted, stop; exhausted → no post, review text kept, loss reported | `lock-check: ok` or `lock-check: lost` / `lock-check: failed task=<id> reason=lock_check_error`; diagnostics entry | vault-api or network outage | the first clear answer decides; bounds: last known `lock_valid_until` minus 120 s and the job's own deadline | reversible |
| Partial environment (some of the three set) | no post; loss reported | `lock-check: failed task=<id> reason=lock_check_config` | misconfigured Job env | fix the executor's Job env; the next run's `## Diagnostics` shows `outcome: success` | reversible |
| None of the three set | no check call; today's behaviour | no check request recorded | n/a | none needed | n/a |
| Secret value leaks into a log, prompt or subprocess env | test fails | AC5 redaction test | n/a | never include the secret outside the header | n/a |

## Security / Abuse Cases

- `LOCK_CHECK_SECRET` is used only as the `X-Gateway-Secret` header; it is never logged, prompted, placed in the subprocess env map, written to the task file or echoed in an error or diagnostics block.
- The check URL comes from the executor's Job environment, never from task content.
- The check is a read-only `GET`; a failed check posts nothing, so an unreachable vault-api cannot produce an outside effect.
- The check response is used only for the `lock_id` / `lock_valid_until` comparison; its other fields are not written to the task file or the prompt.
- The decorator gates every `PrPoster` method, including the failure marker and the dismissal comment, so a lost lock produces no pull-request write of any kind.

## Suggested Decomposition

| # | Prompt focus | Covers DBs | Covers ACs | Depends on |
|---|---|---|---|---|
| 1 | `pkg/lock_check.go`: check client, live-lock predicate, `PrPoster` decorator, tests | 1, 2, 3, 4, 5 | 1, 2, 3, 4, 5 | — |
| 2 | `CreatePrPoster` wiring and the `main.go` env fields; never into the subprocess env map | 1, 2 | 1, 4, 5 | 1 |
| 3 | Prompt sentence naming the host's lock check as the last step before the review post | 4 | 6 | — |
| 4 | `docs/pr-post-back.md`, README, CHANGELOG `## Unreleased` entry, `make precommit` sweep | 5 | 7 | 1–3 |

## Alternatives Considered

- **Have the model call the check from the prompt.** Rejected: the model cannot be relied on to run it, and the secret would have to reach the prompt; the host performs the call and the prompt only names it.
- **Check only `PrPoster.Post` and not the other poster methods.** Rejected: `PostOverrideApprove`, `DismissCurrentReview` and `PostFailureMarker` are also pull-request writes; a decorator around the poster gates them all in one place.
- **Treat a failed check as a normal post failure and let the failure marker post.** Rejected: the failure marker is itself a pull-request write by a worker that no longer holds the lock; the decorator gates it too.
- **Fail open when the check call fails.** Rejected: the design requires failing closed — an unreachable vault-api must not let a possibly-replaced worker post.

## Do-Nothing Option

A worker that paused past its lock, or was replaced by another executor that took the task over, still posts its review to the pull request when it wakes. The task runs twice and the pull request receives two reviews — or a stale verdict on a head it no longer matches — while the task-file lock's remote referee is ignored by the one component that performs the outside effect.
