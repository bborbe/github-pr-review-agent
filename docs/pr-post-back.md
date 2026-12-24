# PR Post-Back — How Reviews Are Delivered to GitHub

After Claude writes the `## Review` section, the execution phase posts the verdict back to the PR as a GitHub review. This document describes the posting contract, the vault-first invariant, diagnostics, and failure routing.

## Vault-First Invariant

`## Review` is written to the task file **before** any GitHub API call. The order in `checkoutExecutionStep.runClaude` is strict:

1. Claude writes the review body as `runResult.Result`.
2. `md.ReplaceSection(Section{Heading: "## Review", Body: runResult.Result})` — review is in vault.
3. `postAndRoute(...)` — GitHub API call happens only after the vault is updated.

This means the review is never lost: if the pod crashes between steps 2 and 3, the controller re-spawns and sees `## Review` already present — `ShouldRun` returns false and the step is skipped (idempotent). If the pod crashes after step 3, the diagnostic block records the outcome.

## What Gets Posted

The poster receives:
- **Verdict** (`approve` / `request-changes`) — extracted from the JSON block at the end of `## Review` by `ParseVerdict`.
- **Summary** — the `## Review` body with the JSON verdict block stripped, via `StripJSONVerdict`. This is the human-readable part GitHub shows on the review.
- **HeadSHA** — the `ref` frontmatter field, used to anchor the review to the exact commit.
- **WorkDir** — the worktree path, used by the poster to read `.maintainer.yaml` for `prReviewer.autoApprove` (read for operator tooling; does not gate the posted event — see spec 060).

`StripJSONVerdict` removes **every** verdict block from the body — not only a single-line `"verdict"`+`"reason"` line, but the pretty-printed multi-line block the reviewer actually emits, and every per-chunk block plus the aggregate block in a chunked review. A block the locator cannot delimit is left in place (fail-open), because the posted event is derived from the verdict alone.

### Demoted bodies

The posted event is derived from the verdict alone (spec 060). When a Go-side gate demotes an `approve` to `request-changes` — the mechanical funnel did not run, a `## Plan` concern is unverified at budget, a blocking finding is present, or the chunked fold saw a chunk request changes — the posted body **opens with the demotion reason on its first line**, followed by the stripped review body. The full review prose survives beneath the reason; the demotion line is never substituted for the review. A model-authored `request-changes` gains no demotion line: its body is exactly the review with the verdict block removed.

### GitHub body length limit (65,536 chars)

GitHub's API rejects PR review bodies, issue comments, and PR descriptions longer than **65,536 characters** with HTTP 422 "Body is too long" (per [REST API docs](https://docs.github.com/en/rest/pulls/reviews#create-a-review-for-a-pull-request)). The poster truncates over-length bodies just below the limit and appends a one-line notice pointing to the full content in the vault `## Review` section. The truncation event is recorded as a `soft-warning` in the diagnostics block so the operator can audit without crashing the agent. In practice, agent reviews run 2-8 KiB; the truncation is a defensive guardrail, not a routine code path.

## The Posting Flow

```
postAndRoute
  │
  ├─ nil poster? → skip (advance to ai_review, no diagnostic written)
  │
  ├─ extract verdict + summary from ## Review body
  ├─ parse PR URL from task preamble (captured before any md mutations)
  ├─ check platform (non-GitHub → skip posting, advance to ai_review, write diagnostic)
  │
  ├─ PrPoster.Post(ctx, PostRequest{...})
  │     │
  │     ├─ task-file lock check (when LOCK_CHECK_URL/LOCK_ID/LOCK_CHECK_SECRET set)
  │     │     → not this run's lock: no PR write of any kind, loss reported
  │     ├─ bot identity self-check (GET /user == BOT_GITHUB_LOGIN)
  │     ├─ autoApprove config read (.maintainer.yaml in worktree) — no gating (spec 060)
  │     ├─ POST /repos/{owner}/{repo}/pulls/{n}/reviews
  │     └─ verify-after-POST (GET /pulls/{n}/reviews to confirm review appears)
  │
  ├─ appendDiagnosticsSection(md, buildDiagnosticBlock(...))
  │     → always written, success or failure, append-only
  │
  └─ route:
        outcome=success OR class=not-a-failure → advance to ai_review
        anything else                           → advance to human_review
```

Note: The planning phase has a separate LGTM posting path via `PrPoster.PostLGTM` for the empty-concerns route. This path bypasses the worktree checkout and posts directly from the planning phase. Failure routes to `human_review` in the same way as the execution posting path.

## Lock Check

Before any pull-request write, the poster checks that the task-file lock still belongs to this run. The check is a host call wrapped as a decorator around the concrete poster, so it gates every `PrPoster` method — `Post`, `PostLGTM`, `PostOverrideApprove`, `PostFailureMarker` and `DismissCurrentReview`.

**Environment contract.** Three variables configure the check, set on the Job by the executor:

- `LOCK_CHECK_URL` — the vault-api check URL for this task (`GET <LOCK_CHECK_URL>`).
- `LOCK_ID` — the lock id this run holds.
- `LOCK_CHECK_SECRET` — the vault-api gateway secret.

When **none** of the three is set the check is disabled and every post behaves exactly as today. When **any one** is set all three are required: a missing or empty variable fails closed as `lock_check_config` (no post, loss reported).

**Holder-side margin.** The check passes only when the fetched lock's `lock_id` equals `LOCK_ID` and its `lock_valid_until` parses as RFC3339 and satisfies `lock_valid_until > now + 120 s` (the 2 minutes skew margin) on the agent's own clock. Any other answer fails closed:

- a different or empty `lock_id` → `lock_id_mismatch`;
- an expired or unparseable `lock_valid_until` → `lock_expired`;
- a non-200 status, timeout, transport error or unparseable body → a check error (`lock_check_error`).

**Check-error retry.** A check error is not a clear answer. The check repeats with growing distance — delays of 10, 20, 40, 80, 160, 240 s (then 240 s each), with no attempt starting after 10 minutes (600 s) from the first failed check — and the first clear answer decides. Retries are bounded by the last known `lock_valid_until` minus 120 s and by the job's own deadline (the earlier of the post step's context deadline and the run's start + `REVIEW_MAX_DURATION`); when either bound leaves no room, the check gives up as `lock_check_error`. Only the retries being exhausted or stopped by a bound without a clear answer is reported as a check error.

**"Not mine" outcome.** When the lock is not this run's (including a check error or a configuration error), the host posts nothing to the pull request — not the review, not a failure marker, not a dismissal comment. The finished review text stays byte-identical in the task file's `## Review` section. The loss is reported through the existing failed-post path: a `## Diagnostics` entry naming `lock_check` and the reason, the log line `lock-check: lost task=<id> reason=<token>` (or `lock-check: failed task=<id> reason=<token>` for a check or configuration error), and the run's result message (`posting failed: lock_check_lost: <reason>`). The run routes `Done` + `human_review`.

**Secret handling.** `LOCK_CHECK_SECRET` is used only as the `X-Gateway-Secret` header of the check request (with the `X-Gateway-Initator: github-pr-review-agent` header). It never appears in a model prompt, a log line, a `## Diagnostics` block, an error message, the task file or the Claude subprocess environment.

## Diagnostic Block Format

One block is appended to `## Diagnostics` per Job run (append-only; history is preserved across re-triggers).

**Success** (compact one-liner):
```
job_run: 2026-05-15T12:00:00Z outcome: success review_id: 12345
```

**Failure** (fenced YAML block):
```yaml
job_run: 2026-05-15T12:00:00Z
trigger_count: 2
outcome: failed
failure_step: post
class: transient
escalate_hint: false
attempt: 2
http_status: 500
error_message: "internal server error"
response_body: "<html>..."
elapsed_ms: 342
```

`failure_step` names the step where the error occurred (`pr_url_extraction`, `pr_url_parse`, `pr_url_platform`, `bot_identity`, `post`, `verify`). `class` is one of `transient`, `permanent`, `unknown`, `not-a-failure`. `escalate_hint` is true when the poster's retry logic recommends human escalation.

When the failed response carried GitHub rate-limit headers, two optional lines are appended after `elapsed_ms`:

```yaml
rate_limit_remaining: 0
rate_limit_reset: 1763000000
```

Each line is emitted only when its header was present, so an ordinary failure with no rate-limit headers produces exactly the block shown above. `rate_limit_reset` is the raw epoch-seconds value of `X-RateLimit-Reset`.

## Failure Routing

| Posting outcome | Class | Next phase |
|---|---|---|
| `success` on LGTM POST | any | `done` |
| `not-a-failure` on LGTM POST | `not-a-failure` | `done` |
| failure on LGTM POST | `transient` / `permanent` / `unknown` | `human_review` |
| `success` | any | `ai_review` |
| any | `not-a-failure` | `ai_review` |
| any | `transient` / `permanent` / `unknown` | `human_review` |

The `not-a-failure` class covers expected non-error states: 422 Unprocessable Entity (PR already closed or merged), duplicate review (already reviewed at this SHA). These are not errors — the review is simply no longer relevant.

`human_review` is a terminal state that routes the task to a human operator. The full diagnostic block in `## Diagnostics` gives the operator everything needed to diagnose and re-trigger if appropriate.

**Every route that sets `NextPhase: human_review` stamps a human owner.** All twelve call sites — soft-budget expiry, the two planning routes, the two execution routes, the two review routes and the five `pr-override` routes — pass through `NewHumanReviewOwnerStep`, a wrapper around each phase step that writes `assignee: $HUMAN_REVIEW_OWNER` and `assignee_reassigned_by: <step name>` whenever the inner result's `NextPhase` is `human_review`. The declaration key is what makes the assignee survive: agent-task-controller treats `assignee` as operator-owned and keeps the on-disk value over a differing incoming one unless that key is present, then consumes it. With `HUMAN_REVIEW_OWNER` unset the wrapper is a no-op (the inner step, unwrapped) and startup logs a warning, so an unconfigured deployment routes exactly as it did before.

**What the stamp does not cover.** The guard keys on `NextPhase`, so it does not fire for a `needs_input` result (`AgentStatusNeedsInput` with an empty `NextPhase`) — the preflight steps and several in-step paths return that shape, and whether the controller maps it onto the `human_review` phase is not visible from this repo. Those records are out of this change's scope: the stamp exists so a record that *lands in* `human_review` has an owner, and the controller's chokepoint only acts on that phase.

## Failure Marker

A run that ends without posting a verdict leaves a best-effort `COMMENT` failure marker on the PR so the block is visible to the operator instead of being invisible on GitHub. The marker carries no verdict and never changes the run's routing.

**Lock-lost exception.** A run whose lock check failed posts no failure marker of any kind. `PostFailureMarker` is itself a pull-request write gated by the same lock-check decorator (see [§ Lock Check](#lock-check)); a worker that no longer holds the lock must not write anything to the PR, so the loss is reported only through `## Diagnostics`, the log line and the result message.

**Triggers — every phase's terminal routings that end without a posted verdict:**

- `run_outcome: post_failed` — the verdict review was attempted and the POST failed (execution phase).
- `run_outcome: no_review` — the run produced no review content, so the verdict post was deliberately skipped (execution phase).
- `run_outcome: budget_expired` — the soft budget expired in **any** phase: the execution phase on both the chunked path (`runChunkedReview`) and the single-run path (`runClaude`), and the planning (`soft_budget_expired:planning`) and ai_review (`soft_budget_expired:review`) phases.

**Delivery.** `PrPoster.PostFailureMarker` calls the existing `postReview(ctx, pr, headSHA, "COMMENT", body)`, i.e. `POST /repos/{owner}/{repo}/pulls/{n}/reviews` with `event: COMMENT`. It reuses the App's existing `pull_requests:write` permission. It is a PR review, not an issue comment — the Issues API is never touched, so no `issues:write` permission is needed.

**Body.** The body is composed only from `run_outcome`, a bounded `failure_reason`, and the run's task identifier. It is hard-capped at 2000 characters, well below GitHub's 65 KiB limit, and truncation backs off to a UTF-8 boundary. It never embeds a response body, a raw error string, or `## Diagnostics` content — the marker is a short, bounded signal, not a diagnostics channel.

**Semantics.** Posting is best-effort: the returned `PostResult` is discarded, no `## Diagnostics` entry is added, and routing, phase, status and `run_outcome` are unchanged. A `nil` poster (local `--skip-post` mode) skips the marker entirely.

**Merge-gate effect.** A `COMMENTED` review does not satisfy branch protection, so the PR stays at `REVIEW_REQUIRED`. The marker makes the block visible without clearing it.

## Superseded Notice

A review that is abandoned because the pull request's head moved past the commit it was running against leaves a best-effort `COMMENT` review on the PR naming the commit it ran against and the head that replaced it. Without it the author sees an unreviewed PR with no explanation.

**Trigger.** The PR is `OPEN` but the task's `ref` differs from the live `headRefOid`. From the in-pod path it always fires: a running pod is itself the proof the run started, and the pod's `TaskContent` cannot carry `job_started_at` (the executor stamps it asynchronously after the Job spec is rendered). From the periodic moot-sweep it fires only when the live record shows the review ran — `job_started_at` set, or the run was cancelled mid-flight (`cancelled_during` set). A queued record the sweep closes before any pod existed posts nothing.

**Delivery.** `pkg/github.Client.NotifySuperseded` runs `gh pr review <url> --comment --body <body>`, i.e. `POST /repos/{owner}/{repo}/pulls/{n}/reviews` with `event: COMMENT` — never the Issues API (`gh pr comment`), so it needs only the App's existing `pull_requests:write` permission. It fires from both the in-pod path and the periodic moot-sweep, because both funnel through the same `closeMoot` closure routing.

**Body.** Bounded at 2000 characters (truncated on a UTF-8 boundary), opening with `Automated review superseded — no review was posted.` and ending with the machine-readable keys `run: <runID>`, `reviewed_ref: <ref>`, `current_head: <headRefOid>`. It never embeds a response body, a raw error or `## Diagnostics` content.

**Semantics.** Best-effort: a failed notice is recorded on `## Resolution` as `notified: false` plus a bounded `notify_error`, and is logged at `Warning` level. It never blocks the closure — routing, phase and status are unchanged. A record that already carries `## Resolution` is never re-notified.

**Merge-gate effect.** The notice carries no verdict, so it cannot satisfy or block branch protection; the PR's merge gate is unaffected.

## Always-Post Review Invariant

After spec 034, every PR that reaches the planning phase produces at least one visible artifact on the GitHub PR — there is no silent-skip path.

**Carve-out — a run that produced no review posts nothing.** The invariant covers reviews the agent actually wrote. A run whose result carries no verdict block (for example a tool-error marker such as `(tool 'WebFetch' unavailable)`) produces no review at all, and posting its fail-closed `request-changes` publishes a blocking review the model never wrote — indistinguishable from a real change request, and it blocks the merge exactly like one (bborbe/nuke#446, 2026-10-11).

`postAndRoute` therefore suppresses the post when the run produced **no review content at all** — an empty body, or a body carrying no markdown heading, which is the shape a tool-error marker has. `pkg.IsNoReviewReason(reason, body)` is the predicate; it appends an `outcome: skipped` diagnostic block and routes to `human_review`.

**A clean review is not "no review".** `empty review text` and a heading-less body conflate two different runs: the model failed to review, and the model reviewed and found nothing. Only the first may be suppressed. `pkg.IsCleanReview(reviewText, planConcernCount)` recognises the second from the narrowest evidence a run can leave behind — a parseable verdict block that says `approve`, no blocking finding, and a `concerns_addressed` list in which every entry carries a concrete disposition (`addressed` / `not-an-issue`) and none was dropped relative to the `## Plan` concern count.

**Where that evidence comes from when the section is empty.** A run's final result is often a closing remark — "the review is complete", a note about a background test — while the review, verdict block included, was emitted in an earlier assistant turn. `reviewRunText` then recovers the last assistant text carrying a verdict block from the session's own transcript (`<config-dir>/projects/*/<session-id>.jsonl`, the file agentlib already reads for `InteractionCount`), and `resolveReviewBody` adopts it, writing it back into `## Review` so the vault holds the text the verdict was parsed from. The APPROVE then posts normally, at the reviewed head SHA. A run with no such evidence anywhere — model error, tool-error marker, empty body, no transcript — still skips and still routes to `human_review`.

**The posted body names the commit it reviewed.** Every verdict post ends with `Reviewed commit: <headSHA>`. `reviewCoversHead` reads that line because GitHub rewrites a review's `commit_id` to the PR's current head once that head moves; without the footer an old approval looks like it covers every later commit and the poster skips re-reviewing the PR forever.

**`no verdict block` alone is deliberately not the signal.** `ParseVerdict` returns that reason just as readily for a real review whose model omitted the JSON block — for example a body whose only content is a `### Must Fix` section. That review did happen, and before this gate existed it posted its fail-closed `request-changes`, which is the correct outcome for a review that found must-fix issues. Suppressing it would hide real blocking findings — a worse failure than the one being fixed. Hence the body is consulted, and only a heading-less body is suppressed. Every other fail-closed reason (funnel did not run, concerns not verified, blocking finding present, malformed JSON, unknown verdict) demotes a review the model **did** write and still posts.

**Known gap — the chunked path.** `runChunkedReview` hands `postAndRoute` a body from `MergeChunkReviews`, which always appends a synthesized verdict block (`pkg/chunk.go`). A chunk whose output is empty or a bare tool-error marker therefore merges to `{"verdict":"request-changes",…}` with an empty chunk section, `ParseVerdict` finds that block, and the review posts — so the false-`CHANGES_REQUESTED` symptom persists for any run that engages chunking. Unchanged by this carve-out and tracked as a follow-up.

This is not the silent skip the invariant forbids: the skip is recorded in `## Diagnostics` as `outcome: skipped` / `failure_reason: no_review_produced`, and the task lands in `human_review` so the operator sees it. The no-review skip posts no verdict review, but it does post a best-effort failure-marker `COMMENT` naming the run (see [§ Failure Marker](#failure-marker)), so the block is also visible on the PR itself. The marker carries no verdict and does not touch `mapVerdictAndSummary` (spec 060).

**Carve-out — a lock-lost run posts no failure marker.** A run whose lock check failed (not this run's lock, a check error or a configuration error) posts nothing at all to the pull request, including the failure marker. The lock check gates `PostFailureMarker` like every other poster method; the finished `## Review` stays in the task file and the loss is reported through `## Diagnostics`, the log line and the result message (see [§ Lock Check](#lock-check)).

**Empty-concerns path (LGTM):** When the planning phase's `## Plan` JSON has `concerns: []` (no concerns flagged), the agent POSTs a `COMMENT` review with body `Reviewed by <BotLogin> — no concerns flagged.` via `PrPoster.PostLGTM`. The `## Verdict` section is written to the vault after the POST succeeds, naming the review id and `COMMENT` event. The task advances to `phase: done`.

**Non-empty-concerns path:** When concerns are non-empty, the existing planning → execution → ai_review flow proceeds unchanged. `## Verdict` is written by the `ai_review` phase after the full review is posted.

**Failure routing:** If the LGTM POST fails (network error, GitHub 5xx/4xx), the task escalates to `human_review`. The `## Diagnostics` block records the failure. This is the same failure routing as the execution-phase posting path.

**BotLogin:** The LGTM body interpolates `BotLogin` (the `BOT_GITHUB_LOGIN` env value resolved by the factory) at runtime. No hardcoded bot login literals in agent code or templates.

**Vault `## Verdict` section (LGTM path):**
```
review_id: 12345
event: COMMENT
```

**Vault `## Verdict` section (full review path — written by ai_review):**
```
review_id: 67890
event: APPROVE  # or REQUEST_CHANGES
verdict: pass
reason: <meta-verdict reason>
```

**Non-GitHub platforms:** If the PR URL resolves to a non-GitHub platform, the LGTM path skips posting and returns `done` immediately. No `human_review` escalation for platform mismatches.

**nil poster:** When `prPoster` is nil, the LGTM path skips posting and returns `done` without writing `## Verdict` or `## Diagnostics`. (Note: `PostLGTM` itself is deprecated and has no non-test callers.)

## nil Poster — Local / Backward-Compatible Mode

`prPoster` is `nil` when `--skip-post` is set on `cmd/run-task`. A nil poster skips the entire posting flow and advances directly to `ai_review` without writing any diagnostic. This preserves backward compatibility with the local CLI mode.

## Dismissal Contract

`dismissPriorReviews` removes bot reviews that were left at **superseded** (older) commit SHAs as a PR accumulates new commits. It never removes a review whose `commit_id` equals the PR's current head SHA.

**Invariant:** a bot review at the current head SHA is always preserved by the dismissal step. The verifier (`verifier.go`) looks for a review at the current head SHA to confirm the POST succeeded — the dismissal step must not remove that artifact.

**SHA filter rule** (source: `pkg/githubposter/poster.go` `listBotReviews`, spec 031):

- Review `commit_id == current head SHA` → **never dismissed** (preserves the just-posted review)
- Review `commit_id != current head SHA` → eligible for dismissal, subject to:
  - bot identity filter: `user.login == BOT_GITHUB_LOGIN`
  - state filter: `COMMENTED` reviews are never dismissed — the GitHub API rejects their dismissal with HTTP 422
  - state filter: `DISMISSED` reviews are skipped in the caller loop (already inactive)

**Re-spawn safety:** if a controller re-spawns a pod on the same head SHA, the second pod's dismissal step returns an empty list (the first pod's review is at the current head SHA, which is preserved). The second pod short-circuits on vault idempotency and the PR ends with the first pod's review intact. This is the intended behavior. When the vault short-circuit does not fire — the first pod POSTed but lost its claim before `## Review` reached the vault — `Post` finds the bot's `APPROVED` / `CHANGES_REQUESTED` review at the head SHA, still dismisses older-SHA reviews, skips its own POST, and logs `post: bot review <id> already at head <sha> — skipping duplicate post` (diagnostic step `skip-existing-at-head`). A `COMMENTED`-only review at the head SHA is not a verdict and does not suppress the POST. The original bug (`commit_id == headSHA` instead of `!=`) caused the second pod to wipe the first pod's review, leaving the PR with zero reviews despite a successful agent run.

## Key Files

| File | Purpose |
|---|---|
| `pkg/poster_types.go` | `PrPoster` interface, `PostRequest`, `PostResult`, `ErrorClass` |
| `pkg/lock_check.go` | Task-file lock check client and `PrPoster` decorator gating every post |
| `pkg/githubposter/poster.go` | Concrete HTTP implementation of `PrPoster` |
| `pkg/githubposter/verifier.go` | verify-after-POST logic |
| `pkg/githubposter/retry.go` | One-retry transient error policy |
| `pkg/steps_checkout_execution.go` | `postAndRoute`, `buildDiagnosticBlock`, `appendDiagnosticsSection` |
| `pkg/factory/factory.go` | `CreatePrPoster` constructor wired into `CreateAgent` |
