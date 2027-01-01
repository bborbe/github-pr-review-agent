# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## Unreleased

- chore: update github.com/bborbe/argument/v2 to v2.13.16, github.com/bborbe/cqrs to v0.6.22, github.com/bborbe/errors to v1.7.5, github.com/bborbe/http to v1.29.4, github.com/bborbe/kafka to v1.31.1, github.com/bborbe/log to v1.7.13, github.com/bborbe/maintainer to v0.56.2, github.com/bborbe/run to v1.13.3, github.com/bborbe/sentry to v1.11.5, github.com/bborbe/service to v1.12.6, github.com/bborbe/vault to v0.13.1, github.com/onsi/ginkgo/v2 to v2.41.1, github.com/onsi/gomega to v1.47.7, github.com/prometheus/common to v0.75.0

## v0.30.1

- fix: accumulate the previously pushed github_api_* counter values before the run-once Pushgateway push, so increase() counts each run instead of reading a flat series

## v0.30.0

- feat: label `github_api_rate_limited_total` with the rate-limit class returned by the shared `bborbe/http` classifier (`primary`, `secondary` or `unclassified`) instead of hard-coding `unclassified`, reading and restoring the response body so the caller still reads it

## v0.29.0

- fix: exclude the paths the repo's `.reviewignore` at the PR base branch matches from the chunked review inventory, so a vendored dependency bump is no longer split into dozens of chunks that exhaust the soft budget; a path the PR deletes is never excluded, so a deleted vendor tree is still reported. Reverses spec 007's watcher-side-only `.reviewignore` rule.

## v0.28.0

- refactor: switch vault domain types from github.com/bborbe/vault-cli/pkg/domain to github.com/bborbe/vault/pkg/domain and bump github.com/bborbe/agent to v0.159.1

## v0.27.0

- feat: gate every pull-request post behind a host-side task-file lock check (`LOCK_CHECK_URL`, `LOCK_ID`, `LOCK_CHECK_SECRET`); with none set the check is disabled, with any set it fails closed, retrying check errors for up to 10 minutes while the lock validity and job deadline allow, and never logging or forwarding the secret

## v0.26.0

- feat: add `cmd/run-task/review-pr.sh`, which reviews one `bborbe/*` pull request on the local machine without the task queue; it posts nothing unless `--post` is given, reads the App key from TeamVault for each run and leaves the caller's Claude configuration untouched
- fix: a review of a second pull request in an already cloned repository failed with `invalid reference`, because the fetch into the cached bare clone updated only the default branch
- fix: `cmd/run-task` panicked with a nil pointer after every finished execution phase because it never set `RunConfig.CurrentDateTime`

## v0.25.1

- fix: bound the `hack/build-cluster.sh` vendor-image rewrite to the `vendor` init container's own `image:` line (a non-golang vendor image no longer leaks the flag into later containers) and keep an `@sha256:` digest pin attached
- fix: derive the `hack/build-job.yaml` `vendor` init container's Go image from the built ref's `go.mod` `go` directive in `hack/build-cluster.sh` (`golang:<directive>`), so a Go bump no longer leaves the build job behind

## v0.25.0

- feat: count this agent's GitHub API calls on the shared `github_api_calls_total` / `github_api_rate_limited_total` counters, split by rate-limit bucket (`core` / `search` / `graphql`) and stamped with `service="github-pr-review-agent"`, the App id as `credential` and `CLUSTER` (default `nuke`), registered on the per-run pushgateway registry. Two boundaries are counted: an in-process HTTP counting transport on the poster, verifier, `/rate_limit` preflight and installation-token clients (filtered to `api.github.com` / `github.com` hosts) and one `gh` exec chokepoint in `pkg/github/exec.go` for all six client invocations plus `gh auth setup-git` (excluded as a non-API subcommand); `gh` invocations are counted, not the child process's HTTP round trips.

## v0.24.2

- fix: CLAUDE.md and the release doc name the new `~/code` paths

## v0.24.1

- test: a chunked review in which one chunk never started posts nothing, even when every started chunk approved. Removing that guard from `runChunkedReview` failed no test before.

## v0.24.0

- feat: add a Forgejo (Gitea-compatible) PR client `pkg/forgejo` — `GetPRBranches`, `PostComment`, and `Approve`/`NeedsWork` via the Forgejo reviews API (`event: APPROVED|REQUEST_CHANGES`), token auth.
- feat: route Forgejo PR URLs to a review path — `prurl.PlatformForgejo` → `runForgejo`; `pkg/config.go` `ForgejoConfig` / `FORGEJO_TOKEN`; `submitForgejoReview` posts APPROVED/REQUEST_CHANGES reviews (body carried in the review) or a plain comment. Bumps `github.com/bborbe/maintainer` for `prurl.PlatformForgejo`.

## v0.23.8

- chore: update golang.org/x/net to v0.64.0, clearing CVE-2026-97044 and CVE-2026-97047 (trivy fails `master` on v0.63.0).

- fix: **a clean review now posts its APPROVE instead of being skipped as "no review produced".** `IsNoReviewReason` treats a `## Review` body with no review content as proof the model failed to review, so `noReviewResult` posted nothing and routed to `human_review` — leaving a PR whose review found nothing at `REVIEW_REQUIRED` forever. The two runs it conflated are now separated: `pkg.IsCleanReview` recognises the narrow evidence a clean run leaves behind (a parseable `approve` verdict, no blocking finding, and every `## Plan` concern carrying a concrete `addressed` / `not-an-issue` disposition in `concerns_addressed`). The evidence is recovered from the session's own transcript (`reviewRunText` → `transcriptReviewText`), because a run's final result is often a closing remark while the verdict block was emitted in an earlier assistant turn; `resolveReviewBody` then adopts that text and writes it back into `## Review`, so the vault holds the text the verdict was parsed from. A run that produced no review evidence anywhere — model error, tool-error marker, empty body, no transcript — still skips and still routes to `human_review`. Every verdict body now ends with the `Reviewed commit: <sha>` footer the poster already reads (`reviewCoversHead`), so an approval keeps naming the commit it covered after the PR head moves — previously nothing wrote that marker, so the at-head check always fell back to `commit_id`, which GitHub rewrites to the current head.

## v0.23.7

- chore: update Go to 1.27.5 and github.com/bborbe/agent to v0.151.0, github.com/bborbe/argument/v2 to v2.13.15, github.com/bborbe/errors to v1.7.2, github.com/bborbe/http to v1.29.0, github.com/bborbe/maintainer to v0.53.0, github.com/bborbe/run to v1.13.1, github.com/bborbe/sentry to v1.11.2, github.com/bborbe/service to v1.12.3, github.com/bborbe/vault-cli to v0.208.0, github.com/onsi/ginkgo/v2 to v2.36.0, github.com/onsi/gomega to v1.45.0

## v0.23.6

- chore: update github.com/IBM/sarama to v1.62.0, github.com/bborbe/agent to v0.150.0, github.com/bborbe/argument/v2 to v2.13.14, github.com/bborbe/cqrs to v0.6.19, github.com/bborbe/errors to v1.7.1, github.com/bborbe/http to v1.28.3, github.com/bborbe/kafka to v1.30.5, github.com/bborbe/log to v1.7.11, github.com/bborbe/maintainer to v0.52.2, github.com/bborbe/run to v1.13.0, github.com/bborbe/sentry to v1.11.1, github.com/bborbe/service to v1.12.2, github.com/bborbe/time to v1.27.31, github.com/bborbe/vault-cli to v0.203.1, github.com/onsi/ginkgo/v2 to v2.35.0

## v0.23.5

- fix: **the security section now mandates a report line, so a real review cannot omit it.** The section was reaching every prompt — the option is wired (`steps_checkout_execution.go:118-120`, `factory.go:335`) and the steer is rendered — yet a completed prod review on `bborbe/claude#313` (`run 1c72cf2e`, `Status: done`, approve verdict) contained **zero** occurrences of `security`, `Dependency scan` or `rule set`, while the dev fixtures reported it. The difference is adherence, not plumbing: the section described the outcome in prose and trusted the model to summarise it. It now states a **mandatory** line in the same register as the plugin's own `Judgment tier:` and `Intent:` headers — `Security tier: ran — 0 findings, rule set <version>`, `… — <N> findings`, or `… — not applicable (no go.mod)` — and says a report omitting it is incomplete.

## v0.23.4

- fix: **the per-run refresh of the `coding` plugin now traverses the sandbox egress proxy, so reviews stop running against the plugin baked into the image.** The `claude` CLI spawns `git` for `plugin marketplace update` with an environment that does not carry `HTTPS_PROXY`, and the sandbox NetworkPolicy admits egress only through the proxy — so the clone to `github.com:443` was rejected in ~1 ms while the same pod's `api.github.com` calls succeeded. Every job logged `claude plugin marketplace update coding failed after 353.474296ms` / `Failed to connect to github.com:443 after 1 ms` and then reviewed against the image's build-time plugin (v0.65.7), silently. The image now writes the proxy into git's config at startup (`hack/entrypoint.sh`), which every git child honours regardless of its environment. Measured 2026-11-30 on sun, job `pr-reviewer-agent-2103471e-20261130184211`; the proxy's own log shows it permits `github.com`, which is why the allowlist was not the fix.

## v0.23.3

- fix: **a review of a repo with no `go.mod` now states a security verdict instead of only a skip note.** The not-applicable path injected the `dependency scan: not applicable (no go.mod)` sentence and nothing else, so the mandated `0 security findings — rule set <version>` line was never written for a non-Go repo — and `bborbe/nuke`, where most bborbe PRs land, has no `go.mod`. Measured 2026-11-25 on `bborbe/nuke#1639`, reviewed by the prod agent on v0.23.2: the whole security content of the review was the skip sentence, while `bborbe/attention-controller#346` (a Go repo) carried the verdict line from the same image. The not-applicable body now also requires the verdict line with the rule-set version, keeping the skip visible and explicitly non-blocking.

## v0.23.2

- fix: **a new head is no longer treated as already reviewed when the previous bot review was an approval.** GitHub rewrites a review's `commit_id` to the PR's *current* head once that head moves, so the poster's "already at head" test compared a floating field: any PR whose last bot verdict was `APPROVED` was suppressed forever, and every later push silently got no review. Measured 2026-11-25 on `bborbe/pr-review-fixtures#31` — a review submitted at 13:06Z reported `commit_id` as the 15:40Z head — where three re-review attempts on the new image all ended `poster.go: skip-existing-at-head` with nothing posted. The poster now decides from the commit the review itself names in its `Reviewed commit:` line, falling back to `commit_id` only when the body carries no such line. A regression spec covers the approval case.

## v0.23.1

- fix: **the security verdict must now carry its provenance and its rule-set version.** The seeded dev test showed the pass running correctly but failing its own evidence contract: a `tls.Config{InsecureSkipVerify: true}` fixture was caught yet reported without a `rule_id`, and the clean control's zero-findings line never named the rule-set version, so it could not be told apart from a review where the security pass never ran. The injected security section now states the provenance contract explicitly — every security finding carries `kind: rule` plus its `rule_id`, `kind: invariant` plus its `invariant_id`, or `kind: toolchain` plus `tool` and `advisory`, and a finding with no provenance must not be emitted — and the clean line must read `0 security findings — rule set <version>`. The version is read at runtime from the coding plugin's own `.claude-plugin/plugin.json`, which is the rule set the review consulted.

## v0.23.0

- feat: **the execution prompt now runs the security pass, and the verdict carries security provenance.** The pre-filled header states whether `SECURITY_REVIEW` is set, and the agent injects the Step 7 dependency-scan outcome ahead of the inlined procedure: clean, vulnerable-dependencies (as `kind: toolchain` findings), not-applicable (a visible, explicitly non-blocking `dependency scan: not applicable (no go.mod)` line for a non-Go repo), or failed (a blocking toolchain finding, so Step 7 stays fail-closed). The output format gained `kind` / `rule_id` / `invariant_id` / `tool` / `advisory` on a comment, with the rule that an unprovenanced security finding must not be emitted. `pkg/citations` ports the plugin's `validate-citations.sh` — the plugin runs it through a `simple-bash-runner` invocation the tool allowlist refuses — and its drop count is injected so a zero-findings line can distinguish "clean" from "suppressed".
- feat: **the security pass's dependency scan now runs in Go over the OSV API.** `/coding:pr-review --security` Step 7 needs a dependency scan, and neither route the plugin names can work here: the runtime image carries no Go toolchain (the Dockerfile copies only `/main` out of the `golang` build stage), so `govulncheck` cannot run at any mode, and a model-invoked scanner is exactly the allowlist-invocation fragility `pkg/funnel.go` was written to remove. `pkg/security` parses `go.mod`, queries `api.osv.dev` (batch + per-vuln detail) and returns `kind: toolchain` findings for the execution prompt to consume. A repo with no `go.mod` reports `not-applicable` explicitly rather than skipping silently; a scan that cannot run reports `failed`, which the prompt injection turns into a blocking toolchain finding — Step 7 stays fail-closed.

## v0.22.1

- chore: remove stale vulnerability ignore IDs that no longer apply

## v0.22.0

- feat: **the execution prompt now tells the model the checkout is already verified and that round trips are the budget.** The review phase is round-trip bound, not token bound: measured on the sun capture 2026-11-20 (n=80), tool execution is 1 s of a 211 s review while 99.5 % is model wait, the wait for a first token is 1.25 s at best and 20 s in the tail, and 63 % of round trips issue exactly one tool call. The pre-filled header now states that the host prepared the checkout (Step 0a-pre's `ALREADY_AT_HEAD` has passed, so no `git fetch`/`rev-parse`/`status`/`branch`/`remote`/`worktree`/`ls` re-check) and instructs the model to issue independent tool calls in the same message. Both statements sit before the inlined procedure and apply to the chunked path too.

## v0.21.0

- feat: **planning- and review-phase budget expiries now leave the PR-visible failure marker.** The marker covered only the three routes reachable from `checkoutExecutionStep`, because `planningStep` and `reviewStep` carried no poster; a run that expired its soft budget in planning or ai_review left the PR silently gated. Both steps now post the same best-effort `COMMENT` marker (`run_outcome: budget_expired`, `soft_budget_expired:planning` / `soft_budget_expired:review`). The ai_review phase's `## Diagnostics` label is now `soft_budget_expired:review` (was `soft_budget_expired:ai-review`), matching the phase name the criterion reads.

## v0.20.1

- fix: the superseded notice now fires from the in-pod path. That path gated on `job_started_at`, which the pod's `TaskContent` can never carry — the executor stamps it asynchronously after the Job spec is rendered — so `NotifySuperseded` was unreachable in production. In-pod callers now pass `reviewRan=true`; the moot sweep keeps the `job_started_at` gate, where it is meaningful because the sweep reads the live record.

## v0.20.0

- feat: leave a best-effort `COMMENT` notice on a PR whose head moved past the commit a review was running against. The notice names the reviewed ref and the replacing head, is capped at 2000 characters, and posts no verdict, so branch protection is unaffected. A failed notice is recorded on `## Resolution` as `notified: false` with a bounded `notify_error` and never blocks the closure.

## v0.19.1

- fix: **bound the post-run Prometheus push so a successful review cannot be killed at the Job deadline.** The push is the last thing the pod does and it ran on the run's own context, so a hanging pushgateway kept the pod alive after its verdict until the Job's 30-minute `ActiveDeadlineSeconds` killed it — and the executor records that kill as `deadline_exceeded` on a review that had already posted. Measured 2026-11-10/11: `bborbe/recurring-task-creator#56` and `bborbe/git-ai-sync#35` each carry `## Diagnostics` `job_run: … outcome: success review_id: <id>` and a `## Failure` `deadline_exceeded` 18–25 minutes later. The push now runs under a 10-second timeout, so it can cost a run at most ten seconds after its verdict.

## v0.19.0

- feat: Add `PrPoster.PostFailureMarker` so a run that ends without posting a verdict can leave a bounded, non-verdict `COMMENT` marker on the PR naming its `run_outcome`, run ID and failure reason. The body is capped at 2000 characters, is built only from those three inputs, and reuses the existing `postReview` endpoint without a verify GET; callers follow in a later prompt.
- feat: post a best-effort failure marker on every execution-phase routing that ends without a posted verdict — a failed post, a deliberate no-review skip, and both chunked and single-run soft-budget expiry. `checkoutExecutionStep.postFailureMarker` resolves the PR itself, skips a nil poster or non-GitHub URL, and discards the result, so a marker failure never changes routing, phase, status or `run_outcome`.
- docs: describe the PR-visible failure marker in the posting contract, the Definition of Done, the architecture overview and the `noReviewResult` comment, and remove the stale statements that a no-review run posts nothing to the PR.

## v0.18.2

- fix: **the budget-expiry diagnostic is stamped from the injected clock, not the wall clock.** `budgetExpiredResult` passed `time.Now()` to `buildDiagnosticBlock`, so every budget-terminated run stamped its `## Diagnostics` entry from the wall clock — unpinnable in a test and diverging from the `jobRunTime` every sibling call site passes. It now takes a `libtime.CurrentDateTimeGetter`; `checkoutExecutionStep` passes its existing field, and `planningStep` / `reviewStep` gained the field plus constructor and factory wiring. The `time.Now()` at `runWithSoftBudget` stays, deliberately: it feeds only `time.Since` and stamps no record.

## v0.18.1

- fix: **a GitHub App installation rate limit no longer ends a review with no verdict.** `classifyError` mapped every 403 to `permanent`, so a rate-limited dismiss-list GET (the most common recorded failure step: 29 of 76 all-time, 11 of 11 in the 2026-11-07→09 window) was never retried and the PR stayed merge-gated. A 403/429 whose `X-RateLimit-Remaining` is `0` or whose body names a rate limit is now `transient`; a plain 403 (bad token, missing permission) stays `permanent`. The retry waits until `X-RateLimit-Reset` (or `Retry-After`, for a secondary limit) when that lies further out than the base delay, capped at 15 minutes — a reset beyond the cap ends the step as `transient` with one attempt rather than parking the pod, since the posting path has no caller deadline. The reset wait applies only when the failure actually is a rate limit, so the phantom-POST verify-GET keeps its normal backoff. Both rate-limit headers are persisted into the `## Diagnostics` block as optional `rate_limit_remaining` / `rate_limit_reset` lines, so the next real rate-limited run leaves the captured pair behind.
## v0.18.0

- feat: add a `check-task-link` gate that fails a PR whose body carries no `Task: <task_identifier>` line, and install a pinned, checksum-verified Trivy release so `test` stops failing on the retired keyring helper
## v0.17.1

- fix: **a record that ended without posting now says so in frontmatter.** Every terminal routing in this agent — a failed post, a deliberate no-review skip, an expired soft budget — returns `Done` + `human_review`, so the controller writes `phase: human_review` and clears `current_job`. The record then reads exactly like a review that completed and is awaiting the operator, and nothing downstream can separate the two: measured 2026-11-09, all 15 of the 33 started records in a two-day window that ended with no verdict read that way. Each of those routings now stamps `run_outcome` (`post_failed` / `no_review` / `budget_expired`) plus a bounded `failure_reason`, so the distinction is machine-readable without parsing the body. Routing, phase, status and the never-posts guarantees are unchanged; a record without `run_outcome` simply took a path that does not stamp it.
- test: **the budget-expiry diagnostic is proven to reach the task file, not just the in-memory markdown.** The existing spec asserted only the `## Diagnostics` section on the parsed markdown, leaving the two transformations after it unexercised — the runner's `md.Marshal` and the deliverer's write. A diagnostic that never reaches the record is the same defect the trace exists to fix. The spec now marshals the mutated markdown, delivers it through the real `factory.CreateFileResultDeliverer`, reads the file back, and asserts the block survived. Test-only; no production behaviour changes.

## v0.17.0

- feat: `make build` resolves `BUILD_TARGET` from a bounded sun probe - sun when reachable, local docker as the fallback. An explicit `BUILD_TARGET` always wins, and the decision prints at parse time so it is visible under `make -n`

## v0.16.7

- fix: **the image now carries the fixed funnel error path.** The Dockerfile pinned `bborbe/coding@v0.65.5`, whose `ast-grep-runner.sh` still passed a failing `rule-checks.sh`'s whole stdout through `jq --arg` — so on a large PR the detail exceeded the kernel's 128 KiB per-argument limit, the runner died with `E2BIG`, and the funnel reported only `runner exited non-zero (jq: Argument list too long)`. That overflow replaced the failure it was meant to report, so the review read as "the funnel is not available in this environment" and a clean large PR was demoted to `CHANGES_REQUESTED` for a cause it never named. Pinned to `v0.65.7`, which builds the detail with `--rawfile` and bounds it to 8192 bytes on a UTF-8 boundary, and appends every error entry with `--slurpfile`. Reproduced in this image against a 302,420-byte payload: `line 322: /usr/bin/jq: Argument list too long` before; exit 0 with `errors[0].kind=rule-checks-error` and an 8227-byte bounded detail after.

## v0.16.6

- fix: **a budget-terminated run now records why it stopped.** `budgetExpiredResult` returned `Done` + `human_review` and wrote nothing to the task body, so its cause lived only in `Result.Message` and was garbage-collected with the Job. A task file from such a run reads `phase: human_review` with an empty `current_job` and stops after `## Plan` — byte-identical to a review awaiting the operator. Measured 2026-11-09 on `bborbe/nuke#1007`, which was the one stalled record of 33 in the 2026-11-07→09 window that no section could explain. It now appends a `## Diagnostics` block carrying `outcome: failed`, `failure_step: soft_budget_expired:<phase>` and `class: permanent`; the routing, the message and the never-posts guarantee are unchanged.

## v0.16.5

- chore: restate the `do-not-merge` gate message to name its bypass actors — the Admin repository role and Integration `3907226`, both `bypass_mode: always` in the `master-protection` ruleset — instead of asserting an unqualified block

## v0.16.4

- fix: **a review whose body is only the verdict block keeps its summary.** `StripJSONVerdict` removes the whole fenced block, so a model that emitted nothing but the JSON left an empty body and the poster substituted `automated review — no summary produced` — discarding a summary the model had written. That placeholder is itself a body disagreeing with the review. The body now falls back to the block's own `summary` field, so what is posted is the review the model produced. The fallback is shared by every body-producing site — the posted review, each `### Chunk i/n` section of a merged chunked review, and `cmd/cli` — and it recovers the summary from a fenced block that is not valid JSON, the same blocks `ParseVerdict` already recovers a verdict from.

## v0.16.3

- fix: **the image now carries the fixed `coding` scripts.** The Dockerfile pinned `bborbe/coding@v0.51.0`, whose `ast-grep-runner.sh` and `rule-checks.sh` still build findings through `jq --arg`, so a single 128 KiB match killed the mechanical funnel with `E2BIG` and fail-closed every clean approve. The Go-side fixes in v0.16.2 could not reach a running reviewer while that pin stood. Now pinned to `v0.65.5`, which bounds each field on a UTF-8 boundary and assembles findings from files.
- fix: **a deletion-only PR is no longer fail-closed.** `v0.65.5`'s runner exits 2 when it is given changed-file arguments and none of them resolve, and `changedFiles` passed deleted paths straight through — so a PR that only removes files reported `Ran: false` and every approve was demoted to `CHANGES_REQUESTED`. The funnel now scans only paths that still exist; a diff with nothing left to scan is the same clean-empty result as a diff with no changes.

## v0.16.2

- fix: **a posted review's body now agrees with its GitHub event.** `StripJSONVerdict` removes every verdict block — not only a single-line `"verdict"`+`"reason"` line — so the pretty-printed block the reviewer actually emits, and every per-chunk block in a chunked review, no longer reaches the posted body; and a gate-demoted `approve` now opens its body with the demotion reason instead of posting `CHANGES_REQUESTED` beneath an `approve` body. Each of the four Go-side demotion producers names itself on the first line — funnel did not run, unverified concerns at budget, blocking finding present, and the chunked fold — while the full review prose survives beneath it. A model-authored `request-changes` gains no such line and keeps its prose verbatim, minus the verdict JSON.

## v0.16.1

- chore: update github.com/bborbe/agent to v0.138.0, github.com/bborbe/argument/v2 to v2.13.9, github.com/bborbe/cqrs to v0.6.15, github.com/bborbe/errors to v1.6.6, github.com/bborbe/http to v1.26.32, github.com/bborbe/kafka to v1.29.11, github.com/bborbe/log to v1.7.6, github.com/bborbe/maintainer to v0.51.0, github.com/bborbe/run to v1.11.10, github.com/bborbe/sentry to v1.10.7, github.com/bborbe/service to v1.11.2, github.com/bborbe/time to v1.27.25, github.com/bborbe/vault-cli to v0.186.2, github.com/onsi/ginkgo/v2 to v2.34.0

## v0.16.0

- feat: build the reviewer image inside a cluster via `make build BUILD_TARGET=<cluster>`; the moot-sweep targets stay operator-side local builds

## v0.15.5

- chore: Update `github.com/bborbe/agent` to `v0.134.1`, which carries the result-deliverer phase-advance fix introduced in v0.132.5: a delivery that advances no phase no longer republishes the Job-start phase over a phase an executor had already advanced. Before it, a late publish rewrote the on-disk `phase` back to the value the run started from, un-parking a task an executor had moved to `human_review` and letting it run again on a second cluster. Single-module bump — the indirect block is unchanged and the alpha `k8s.io/*` bump that sank `#65` is absent.

## v0.15.4

- fix: **`moot-sweep`'s live read now authenticates, and says so when it cannot.** `vault-api` applies `gatewaySecretMiddleware` to every `/api/v1/*` route whenever `GATEWAY_SECRET` is non-empty, and the deployed `vault-api-openclaw` does set it — as an **env var**, which binds to the same flag (`vault-api main.go:56` `arg:"gateway-secret" env:"GATEWAY_SECRET"`). The previous revision inferred "no auth" from a grep of the container's `args`, where the flag never appears, and the read would have 401'd in production. `VAULT_API_GATEWAY_SECRET` is now sent as `X-Gateway-Secret` when set, and an empty value logs a startup warning naming the exact consequence — every read 401s and the sweep closes nothing — because the failure is otherwise invisible: the sweep fails closed, which looks identical to a quiet topic. Three tests pin the behaviour: the header is sent when configured and absent when not, a 404 stays "record gone, not an error", and a 401 surfaces as an error so the sweep fails closed rather than silently deciding from a stale snapshot.

## v0.15.3

- fix: **`moot-sweep` decides from the live task record, not the replayed Kafka event.** The tracker's copy comes from the event topic and can be arbitrarily older than the file — `OffsetOldest` replay rebuilds it from whatever was last published, which for a task whose job was assigned months ago is a snapshot predating the executor's `current_job` write. Deciding from it produced two measured defects on the first live pass (2026-10-29, 518 closures in 15 minutes): **five records whose PR was MERGED were closed as `aborted`**, because `prStateCheck`'s terminal-state guard read a snapshot still saying `in_progress` and routed a record that was already terminal on disk; and **four were stamped `spawn_state: none` while the file carried a real `current_job`**, so the field SC1 relies on to prove "no reviewer Job was ever created" answered the opposite. A new `MootTaskReader` reads `GET /api/v1/tasks/{id}` before every decision and the sweep parses the LIVE frontmatter and body, so the guard, the routing and `spawn_state` all see the same record a human would. Three behaviours are deliberate: an unreadable record is **fail-closed** (not closed, logged, retried next pass) rather than closed on an unknown state; a 404 is "the record is gone", also not closed; and an empty `VAULT_API_BASE_URL` falls back to the event snapshot with a startup warning instead of crashlooping — a loud degradation, not a silent one, because the stale-snapshot defects return with it. Four tests assert the live/event divergence directly (already-terminal live record, live `current_job` present, live `current_job` absent, record gone), which is the only shape that catches either bug — a test whose live record mirrors its event passes with the defect present.

## v0.15.2

- fix: **every record routed into `human_review` now carries a human owner.** This agent reaches that phase from twelve call sites across four steps, and none of them wrote an `assignee` — the controller's `human_review` chokepoint then cleared whatever the record had, so a record whose PR was still open sat in neither the human's queue nor any agent's. A single wrapper step (`NewHumanReviewOwnerStep`) around the planning, execution, review and override steps stamps `HUMAN_REVIEW_OWNER` as the `assignee` on any result whose `NextPhase` is `human_review`, so a new routing site added inside a step is covered automatically; every other result passes through untouched — including a `needs_input` result, which carries no `NextPhase` and whose controller-side phase mapping is not visible from this repo. It also writes `assignee_reassigned_by`, without which agent-task-controller's operator-owned-assignee guard keeps the on-disk agent assignee and discards the stamp — a silent no-op that would look correct in review. `HUMAN_REVIEW_OWNER` unset disables the stamp and logs a startup warning: no person's name is hard-coded, and the deploy supplies the value. The value is read from the process environment in **both** entry points — the pod (`main.go`) and `cmd/run-task` — and injected into the factory's env map, which is the only channel the wrapper ever sees; without that injection the owner resolved empty and the whole stamp was a no-op. A value that is not a valid GitHub login — wrong charset, interior whitespace or newline, a `[bot]` suffix, or longer than GitHub's 39-character limit — is trimmed, rejected and warned about at startup rather than written into task frontmatter, where it would corrupt the YAML the controller parses; an over-long value matters specifically because it would be stamped and then never match the controller's `HUMAN_ASSIGNEES` set, reproducing the unowned record. Both entry points log that warning. The controller half (retaining a configured human at the chokepoint) ships separately; without it this stamp is wiped on the next result write.

## v0.15.1

- fix: stop a single undecodable Kafka message from killing `moot-sweep`. The task-event handler returned an error when `json.Unmarshal` failed, and the consumer starts at `OffsetOldest` and rebuilds its whole view on every restart — so one bad message was replayed on every start rather than failed once. The first dev deploy died on it and restarted into the same message three times in under three minutes: `application failed: run failed: consume message failed: consume message failed: unmarshal task event: unexpected end of JSON input`. Two shapes are now skipped instead of fatal, both named in `decodeTaskEvent`: an empty value, which is a Kafka **tombstone** left by topic compaction, and a value that is not JSON, which is another producer's event on the same topic. Neither carries task state, and neither may take the sweep down. ⚠️ The skip is deliberate rather than lenient: a consumer that dies on replay-visible input can never make progress, so tolerating it is the only behaviour that converges.

## v0.15.0

- feat: close moot PR-review tasks without spawning a reviewer pod. A new `moot-sweep` Deployment consumes the task-event topic, applies the shipped `prStateCheck` routing on a fixed five-minute tick, and publishes closures through the same CQRS command path the reviewer uses — aborted + superseded when the commit is no longer the pull request's head, completed for a merged or closed-unmerged pull request. Each closure carries `closed_by: sweep` and `spawn_state` (`none` / `job_assigned`), so a task closed before any pod existed stays distinguishable from one closed after a job was assigned; the in-pod path writes neither field, a GitHub error closes nothing, and a task whose commit is still the head is never touched.

## v0.14.6

- fix: bump `golang.org/x/net` to v0.62.0, clearing GO-2026-6860 (quadratic complexity when coalescing text nodes in html) and GO-2026-6866 (ancestor namespace transitions when rendering raw text). `make vulncheck` failed on master with both findings; it now exits 0.

## v0.14.5

- fix: drop the checkout-mutating commands from the execution allowlist. Chunk reviews run concurrently in one shared worktree, and `executionTools` still granted `git fetch`, `git worktree`, `git branch` (plain and `git -C *` forms) and `rm -rf` — one chunk running them could mutate or delete the checkout its siblings and the posting step read, guarded only by an unenforced prompt notice. Go already owns every fetch, worktree add/prune and cleanup (`pkg/funnel.go`, `pkg/git`), so the review loses nothing; the prompt notice stays as defence in depth. A test now locks the allowlist to an exact list and asserts no entry or wildcard matches `git fetch origin`, `git -C /x worktree add y`, `git branch -D z` or `rm -rf /x`.

## v0.14.4

- fix: pass the egress proxy variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` and their lowercase forms) through to git subprocesses when a GitHub token is configured. Every git operation that ran with a token — bare clone, fetch, worktree add, worktree prune — inherited only `HOME`, `PATH` and `GH_TOKEN`, so a sandbox that admits egress only through the proxy refused the clone in milliseconds while the same pod's API calls succeeded. Unset proxy variables still contribute no entry, and the child environment is not widened beyond the allowlist.

## v0.14.3

- fix: record job usage so `agent_job_*` metrics stop reading zero. `RecordUsage` was never called, so every reviewer Job reported `agent_job_turns_total 0` and `agent_job_rate_limit_retries_total 0` — the counters existed (pre-initialized, whole registry pushed) and were never fed, which is the blind state a metric cannot be trusted out of. A `pkg`-level decorator records the token and turn cost of **every** invocation. Planning, ai_review and healthcheck share the factory-built runner; the execution phase builds its own runner per worktree in `buildRunner` and wraps it in the same decorator, because that path is where the bulk of the token spend happens and leaving it raw would have made the metric misleading rather than fixed. The error path records too: since agent v0.129.0 a failed attempt carries the usage it actually consumed, and a run that spent three rate-limited invocations before succeeding cost four times what its result reports — dropping that would under-report exactly the runs the rate-limit counters exist to explain. Verified on dev before wiring: after the `PUSHGATEWAY_URL` fix the push succeeds (`prometheus push completed`, series present) while the value stayed `0`, which is what isolated transport from the missing call.

## v0.14.2

- fix: bump `github.com/bborbe/agent` v0.113.0 → v0.129.0, which brings in-pod rate-limit retry. The Claude CLI exhausts its own ten API retries in roughly five minutes and exits 1, which this reviewer could only record as a crash — `retry_exhausted_429` was 62 of 136 crashes (45.6 %) in the measured population. The runner now re-reads the CLI's own `api_retry` evidence and re-invokes up to three times with jittered exponential backoff, refusing any retry that cannot finish inside the phase budget minus five minutes so a rate-limit crash is never traded for a `deadline_exceeded` one. Every review step inherits the fix, because they all reach the CLI through the same budget wrapper. The transitive bumps this requires (`cqrs` 0.6.13, `errors` 1.6.4, `kafka` 1.28.6, `vault-cli` 0.178.3) are the minimums agent v0.129.0 declares, not a discretionary sweep.

## v0.14.1

- fix: fail a pr-review task at the phase preflight when its body carries no GitHub PR URL, instead of running planning, execution and a full Claude review and only failing in the post step with `failure_step=pr_url_extraction` (discarding the finished review); a new `verify-pr-url` step is prepended to every phase alongside the token check, so a run entering at `execution` — which skips the planning prompt that already specifies `needs_input` for a missing URL — cannot route around it, and it returns `needs_input` rather than `failed` because a missing URL is a task for the operator to complete, not a code fault to retry (2026-10-24 prod incident, task 55d44221)

## v0.14.0

- feat: `pr-override` tasks accept frontmatter `override_reason`; `trivial-bot-bump` posts a mechanical APPROVE whose body names the rule and states no LLM review ran (github-pr-watcher emits it for trivial bot dependency bumps in repos opted into `autoMerge.trivial` + `prReviewer.autoApprove`; operator decision 2026-10-23); an empty reason keeps the label-override body unchanged; an unknown reason posts nothing and routes to `human_review`

## v0.13.0

- feat: review a multi-chunk PR's chunks concurrently, up to `REVIEW_CHUNK_CONCURRENCY` (default 3), so a large PR finishes inside `REVIEW_MAX_DURATION` instead of salvaging without a verdict; chunk outputs still merge in chunk order into one posted verdict, the concerns gate keys on the worst chunk's own budget consumption (`max(elapsed_i / budget_i)`), each chunk's prompt states its own budget and warns when the worktree is shared, and a budget expiry or runner failure cancels every in-flight chunk

## v0.12.0

- feat: stop a running execution / ai_review claude call when its PR merges, closes or its head moves — a poll every `PR_STATE_POLL_INTERVAL` (default 60s, 0 disables) cancels the call and writes the existing `## Resolution` with a new `cancelled_during` field, instead of finishing the review and discarding it; planning is not watched

## v0.11.9

- chore: update github.com/bborbe/agent to v0.113.0, github.com/bborbe/kafka to v1.28.5, github.com/bborbe/service to v1.11.1, github.com/bborbe/time to v1.27.18

## v0.11.8

- fix: skip the review POST when the bot already has an APPROVED / CHANGES_REQUESTED review at the head SHA, so a re-run after a lost claim posts no second, possibly contradicting review (older-SHA reviews are still dismissed)

## v0.11.7

- chore: update Go to 1.27.3 and github.com/bborbe/agent to v0.112.0, github.com/bborbe/argument/v2 to v2.13.6, github.com/bborbe/cqrs to v0.6.12, github.com/bborbe/errors to v1.6.3, github.com/bborbe/kafka to v1.28.4, github.com/bborbe/maintainer to v0.50.12, github.com/bborbe/sentry to v1.10.5, github.com/bborbe/service to v1.11.0, github.com/bborbe/time to v1.27.17, github.com/bborbe/vault-cli to v0.177.0, github.com/onsi/ginkgo/v2 to v2.33.1, github.com/onsi/gomega to v1.44.0, github.com/prometheus/client_golang to v1.25.0

## v0.11.6

- fix: **stop capping each review chunk at an equal share of the time budget.** `ChunkDeadline` granted chunk *i* of *N* `(outerDeadline - now) / remainingChunks`, and because a chunk cut at its deadline ends the **whole** review as a salvage, the first chunk's cap decided every later chunk's fate. Measured 2026-10-18 on `bborbe/coding#172`: chunk 1/5 was cut at `5m00.059s` against a `25m/5 = 5m00s` share, mid-verification, and the review salvaged to `human_review` with no verdict — three consecutive `bborbe/coding` reviews died this way (chunks 1/5, 1/7, 1/8). The same arithmetic is why splitting the PR made it worse rather than better (`25m/8 = 3m07s`). A chunk now gets the outer deadline less a 60s floor reserved for each chunk after it, so the first chunk — the one carrying the setup cost (guide read, repo orientation) — may take the time it needs while the outer `MaxReviewDuration` stays the hard stop for the whole review. A review whose first chunk genuinely needs the whole budget cannot fit under any allocation, so reserving more than the floor would buy nothing. ⚠️ The original report attributed these salvages to the selector-guide lookup; that diagnosis is falsified — the guide resolves at both candidate paths, and the hunt cost ~16s of a 300s chunk budget.

## v0.11.5

- fix: fall back to the streamed `Partial` text when the run's final `Result` carries no verdict block, so a review the model wrote mid-run still posts instead of being skipped. The model can emit the whole review — verdict block and all — and then end on a follow-up turn (e.g. reacting to a background test run finishing), leaving `Result` holding only that closing remark. `ParseVerdict` then fail-closes on it with `no verdict block`, and the no-review gate suppresses the post, so the PR reads downstream as one that simply never got reviewed. Observed on `bborbe/nuke#495` (2026-10-15): the run produced a complete `approve` review at 14:08 and ended at 14:14 on "The background test run completed successfully ... The review stands as written above." (116 chars), so nothing posted and the PR sat at `REVIEW_REQUIRED` until a second run happened to end on the block. `reviewBodyFromRun` prefers `Result` whenever it carries a block, so an ordinary run is unchanged; the fallback is strictly additive and `## Review` keeps holding the text the verdict was parsed from. This is the same defect class `bborbe/agent-sentry-issue-analyzer#85` fixes in that agent's resolver — `Result` is the final turn only, and the streamed `Partial` is where a mid-run block survives. ⚠️ The v0.11.4 note that "`no verdict block` alone is deliberately not the signal" still holds and is untouched: this changes which text the verdict is parsed *from*, never whether a block-less review posts.

## v0.11.4

- fix: stop a run that produced no review from posting a blocking `CHANGES_REQUESTED` on the PR. `ParseVerdict` fail-closes to `request-changes` when the `## Review` body carries no verdict block, and `postAndRoute` posted that unconditionally — so a run whose result was a bare tool-error marker (`(tool 'WebFetch' unavailable)`, bborbe/nuke#446, 2026-10-11) published a review the model never wrote and held the PR from merge exactly like a real change request. The post is now suppressed when the run produced **no review content at all** — an empty body, or a body with no markdown heading, the shape a tool-error marker has — via `pkg.IsNoReviewReason(reason, body)`; an `outcome: skipped` diagnostic block is appended and the task routes to `human_review`. **`no verdict block` alone is deliberately not the signal**: `ParseVerdict` returns it just as readily for a real review whose model omitted the JSON block (e.g. a body whose only content is a `### Must Fix` section), and that review must keep posting — suppressing it would hide real blocking findings, a worse failure than the one fixed here. For the same reason the gate is **not** keyed on `isFailClosedReason`, whose other five reasons (funnel did not run, concerns not verified, blocking finding present, malformed JSON, unknown verdict) are legitimate demotions of a review the model **did** write. `docs/pr-post-back.md` § Always-Post Review Invariant records the carve-out and the known gap: the **chunked-review path is not covered** — `MergeChunkReviews` always appends a synthesized verdict block, so a chunk with empty output still posts; tracked as a follow-up.
- fix: deny `WebSearch` and `WebFetch` for every session in the image, so a vLLM-backed reviewer can never trigger the `server_tool_use` crash that produced the no-verdict body above. The backend rejects that content block (`400 Content-Block-Typ "server_tool_use" wird nicht unterstützt`), and the CLI declares the `web_search_20250305` server tool only inside `WebSearch`'s own side-query — so removing the tool from the toolset removes the crash. The lever is `permissions.deny` in `claude-config/settings.json`, **not** `--allowedTools`: the allowlist is permission-only and never removes a tool from the toolset, which is why the reviewer's existing `executionTools` list never excluded `WebSearch` in the first place, and why the original plan to "remove web_search/WebFetch from `executionTools`" was a no-op. Verified against claude-code 2.1.296 by reading the `tools` array of the `system`/init event; the top-level `disallowedTools` settings key does **not** work, and no `bborbe/agent` version passes `--disallowedTools`, so a settings file is the only in-repo route.

## v0.11.3

- fix: bump `osv-scanner` to v2.6.0 and `golang.org/x/net` to v0.60.0 so the Linux vulnerability gates stop failing. v2.3.1 pins `golang.org/x/tools` v0.38.0, whose SSA builder aborts with `unexpected expr: *ast.KeyValueExpr` on the promoted-field composite-literal key Go 1.27 permits in the Linux stdlib, so a repo on the old pin passes locally on darwin and fails only in Linux CI. `x/net` v0.58.0 carries `GO-2026-6603/6610/6611/6612/6617`, which fail both `vulncheck` and `trivy`.

## v0.11.2

- chore: bump the `GOLANGCI_LINT_VERSION` pin to v2.14.0 and dispose of the one finding it newly raises. v2.13.1's bundled type-checker cannot read Go 1.27 stdlib export data (`could not load export data: internal error in importing "internal/goarch" (cannot decode "internal/goarch", export data version 5 is greater than maximum supported version 4)`), so `make precommit` is red on a Go 1.27.2 toolchain — reproduced on the host and inside the `claude-yolo` container — a blocker beyond lint itself, since dark-factory's preflight refuses to start on a broken baseline (`preflight baseline broken — dark-factory exiting`). v2.14.0 is the first release whose parser reads the new export-data version and clears those `typecheck` errors; its stricter gosec taint analysis then reports `G703` (path traversal) at `cmd/mint-iat/main.go:132`, where `filepath.Clean` no longer counts as a sanitizer. Dispositioned at that one site with a scoped `//nolint:gosec` and a rationale, leaving the rule enabled repo-wide.
- chore: bump `golang.org/x/net` v0.58.0 → v0.60.0 (with `golang.org/x/{crypto,mod,sync,sys,term,text}`) and the `go` directive 1.27.1 → 1.27.2, so `make precommit` exits 0 end to end. Both were masked behind the `lint` failure above and surfaced only once it cleared: `vulncheck` then reported 5 advisories against `golang.org/x/net` v0.58.0 (GO-2026-6603, GO-2026-6610, GO-2026-6611, GO-2026-6612, GO-2026-6617 — all HTTP/2 issues fixed in v0.60.0), and `osv-scanner` reported 8 Go stdlib advisories against the `go 1.27.1` directive (GO-2026-6603, GO-2026-6605, GO-2026-6607, GO-2026-6608, GO-2026-6610, GO-2026-6611, GO-2026-6613, GO-2026-6617 — fixed in 1.27.2). Neither is a regression from this change: both are time-triggered OSV database updates, and a control run of `make vulncheck` on the unmodified tree reproduces the failure identically. The `go` directive bump makes CI install Go 1.27.2 (`actions/setup-go` reads `go.mod`), which is exactly why the linter bump above has to ride in the same PR — see `Go - Update Version`. The build image moves in lockstep with the directive (`Dockerfile:2`, `golang:1.27.1` → `golang:1.27.2`), matching every prior Go bump in this repo's history — otherwise the build stage runs a toolchain older than the module's directive and falls back to downloading `go1.27.2` mid-build.

## v0.11.1

- docs: Remove the dark-factory approval gate from this repo's `CLAUDE.md`. It contradicted the global `execution-phase-no-reask` carve-out and would have stopped every spec and prompt approval.

## v0.11.0

- feat: wire the chunk core into the execution step — a PR whose `PartitionReviewChunks` reports more than one chunk is now reviewed one scoped pass per chunk, sequentially, each prompt naming its own files (code-fence-neutralized) and carrying only that chunk's funnel findings (`FilterFindingsByBasenames`); each chunk runs under its own deadline (`ChunkDeadline`: the earlier of the whole-review budget and an equal share of the remaining time with a 60s floor), a deadline-cut chunk salvages its partial under `## Salvage` naming the chunk and routes to `human_review` exactly as a whole-review budget expiry does, a non-deadline chunk error keeps the failed/controller-retry path and writes no review, and the chunk outputs merge deterministically into one `## Review` carrying one verdict (the worst of the chunk verdicts) posted through the unchanged posting path; the concerns gate is handed the SUM of the chunk runs' elapsed time, and below the threshold — or when the added-line counts could not be computed — the review still runs once, unscoped, with the clone and the mechanical funnel each running exactly once per review
- feat: add the chunked-review core — `FunnelResult` now carries a changed-file inventory (`ChangedFiles`, path + added-line count over the funnel's resolved diff base, binary entries count 0, with `InventoryDetail` set and chunking skipped when the numstat call fails), and `pkg/chunk.go` adds `PartitionReviewChunks` (path-sorted greedy partition with `_test.go` sibling pairing, ~300 added lines / ~15 files per chunk, never splitting a file, one chunk at or below the 500-line engage threshold) plus `MergeChunkReviews` (deterministic worst-wins merge into one body with one `### Chunk <i>/<n>` section per chunk and exactly one verdict block, applying `ApplyBlockingGate` per chunk and carrying the union of `concerns_addressed` entries into the synthesized block); the three thresholds are read from `REVIEW_CHUNK_ENGAGE_ADDITIONS` / `REVIEW_CHUNK_MAX_ADDITIONS` / `REVIEW_CHUNK_MAX_FILES` and validated at startup (`ValidateReviewChunkConfig` rejects any value below 1, naming the variable) in both `main.go` and `cmd/run-task/main.go`
- feat: review oversized PRs in bounded chunks — a PR whose reviewable added lines exceed `REVIEW_CHUNK_ENGAGE_ADDITIONS` (default 500) is partitioned path-sorted into chunks of at most `REVIEW_CHUNK_MAX_ADDITIONS` (300) added lines and `REVIEW_CHUNK_MAX_FILES` (15) files, a file is never split and `X.go` always shares a chunk with its `X_test.go` sibling, each chunk runs one review scoped to its own files with the funnel findings for those files only, and the chunk outputs merge worst-wins into exactly one posted review; below the threshold the review path is unchanged, and each chunk run logs `review chunk <i>/<n> files=<F> additions=<A>`

## v0.10.1

- test: add the `bborbe/dark-factory#86` geometry as a second fixture and budget-keyed row pair in the unverified-concerns table — a clean `approve` carrying one benign `not-verified` concern (Docker Hub image availability) alongside two `not-an-issue` concerns must stand on a short run and fail closed on a budget-heavy one
- docs: correct three stale evidence commands in spec 004 — AC 10's review selector named the *prod* bot login on a dev-stage check, AC 11's pod selector (`-l app=pr-reviewer-agent`) matched no pods at all, and AC 8's CHANGELOG grep was scoped to `## Unreleased`, which stops existing the moment the release cuts

## v0.10.0

- fix: key the unverified-concerns fail-close gate on the run's elapsed time against the soft budget (≥0.8 consumed) instead of on concern prose — a `not-verified` concern on a run that finished well inside its budget is provably a mislabel and no longer demotes a clean `approve` to `CHANGES_REQUESTED` (2026-09-10 bborbe/nuke#216, review_id 5172635280), a budget-heavy run that left concerns unexamined still fails closed, and the two prose-matching regexes (`mustTierBlockerPattern`, `benignVerificationGapPattern`) are deleted so no pattern matches concern prose anywhere in the demotion path; `runWithSoftBudget` now returns the run's elapsed wall-clock time and the model-facing schema drops the "explains the gap as benign" escape hatch

## v0.9.0

- feat: diff-anchor the mechanical funnel findings — the ast-grep findings injected into the execution prompt are now filtered to the exact lines a PR changed (basename match plus 0-based-to-1-based line-in-range against `git diff --unified=0` hunks), so pre-existing debt on untouched lines never reaches the model, never blocks, and costs no review tokens; a diff that introduces a genuine defect still surfaces it; any failure to compute the changed lines fails closed (`Ran: false`), so a broken filter can never silently un-block a diff

## v0.8.0

- feat: add .reviewignore for the PR size gate

## v0.7.0

- feat: decouple the merge verdict from severity — each review comment now carries a `blocking` flag (with `blocking_reason` when set); the execution prompt marks a finding blocking only on concrete evidence (build/test breakage, production regression, security defect, correctness defect, merge-gate requirement, functional no-op), and the Go side fail-closes an `approve` that carries any blocking comment to `request-changes` (`ReasonBlockingFindingPresent`), with comments missing the new field falling back to the old severity roll-up so pre-existing debt on lines a PR did not touch no longer blocks it; ai_review's consistency check is re-keyed from severity to blocking and its hallucination check now keys on the cited file's presence in the diff's changed files

## v0.6.12

- fix: pin the coding plugin marketplace to `bborbe/coding@v0.51.0` in the Dockerfile runtime stage — the unpinned `claude plugin marketplace add bborbe/coding` silently resolved to a coding plugin version missing `docs/selector-mode-guide.md`, which made selector-mode reviews fail with a Must-Fix CRITICAL (observed 2026-07-23, fixed transiently by rebuild); the pin makes image rebuilds deterministic

## v0.6.11

- chore: update Go to 1.27.1 and github.com/bborbe/agent to v0.83.0, github.com/bborbe/cqrs to v0.6.8, github.com/bborbe/errors to v1.6.1, github.com/bborbe/kafka to v1.25.15, github.com/bborbe/maintainer to v0.50.0, github.com/bborbe/service to v1.10.13, github.com/bborbe/time to v1.27.14, github.com/bborbe/vault-cli to v0.126.3

## v0.6.10

- fix: `make build` refuses to stamp a version onto a tree that is not that version's tag (`check-version-tag`, escape hatch `ALLOW_UNTAGGED_BUILD=1`). `VERSION` defaults to the newest tag repo-wide, so an operator-run build from an untagged or older tree silently republishes under the newest tag. The guard compares `git describe --exact-match HEAD` against `$(VERSION)` and exits non-zero on mismatch.

## v0.6.9

- chore: update github.com/bborbe/agent to v0.87.0, github.com/bborbe/vault-cli to v0.121.3

## v0.6.8

- chore: update github.com/bborbe/agent to v0.86.0, github.com/bborbe/argument/v2 to v2.13.2, github.com/bborbe/cqrs to v0.6.10, github.com/bborbe/errors to v1.6.0, github.com/bborbe/kafka to v1.25.11, github.com/bborbe/maintainer to v0.50.5, github.com/bborbe/sentry to v1.10.1, github.com/bborbe/service to v1.10.11, github.com/bborbe/time to v1.27.12, github.com/bborbe/vault-cli to v0.121.2, github.com/onsi/gomega to v1.43.0

## v0.6.7

- fix: tier-key the `HasUnverifiedConcerns` fail-close gate — a `not-verified` concern now fail-closes an `approve` only when it is a MUST-tier blocker or a bare unexamined admission; a benign explained concern (e.g. "Go 1.27 toolchain not available in the review sandbox; CI precommit is the gate") passes, so a clean approve can no longer post a false `CHANGES_REQUESTED` (observed 2026-09-01 Seibert-Data/quickbooks#4 on the octopus fleet). The verdict-schema prompt (`execution_output-format.md`) mirrors the rule: examined-but-toolchain-limited concerns are `not-an-issue` with the verifier named in `detail`

## v0.6.6

- fix: make the `concerns_addressed` disposition a structured field (`addressed` | `not-an-issue` | `not-verified`) and read it directly in `HasUnverifiedConcerns` — an `approve` whose concerns were all examined now posts as `APPROVED` no matter how the model worded its explanations, ending the recurring false `CHANGES_REQUESTED` on clean approves (observed 2026-08-24 bborbe/nuke#68 and 2026-08-30 bborbe/discord-assistant#37); legacy bare-string entries still demote on a `not verified` substring

## v0.6.5

- fix: resolve the ai_review PR URL with `ExtractPRURL` (searches pre-H2 sections) instead of a bare preamble match, and skip the inline diff instead of failing when no URL is found — v0.6.4 swapped the old "gh is not available" false-fail for `ai_review: no GitHub PR URL in preamble — cannot fetch diff`, which failed every run whose task carried the URL outside the preamble (observed on dev, bborbe/go-skeleton#98). Missing URL is now a skip, mirroring `callVerifier` and the dismiss path; a diff-fetch error stays fail-closed

## v0.6.4

- fix: ai_review verifier now verifies hallucinated citations against the PR raw diff embedded inline in the verifier preamble (host-fetched via `gh pr diff`, supplied under `## Environment` as `PR Diff` + `Posted Review Comments`) instead of a model-run `gh pr diff` shell-out — the false "gh is not available" failure disappears and the check always has real ground truth — and the ai_review tool allowlist drops its `gh pr` Bash entries (reviewTools is now `Read`/`Grep` only)
- test: regression-lock the ai_review verifier inline-diff behavior — Ginkgo rows assert the diff + posted review comments reach the verifier prompt, a sound review passes without `human_review` escalation, and a fabricated citation still fails with the hallucination naming the fabricated comment (`pkg/steps_review_test.go`); the `ReviewTools` allowlist test locks `Read`/`Grep` only (`pkg/factory`); `PRDiff` subprocess tests cover the shell-out + error surface (`pkg/github/client_test.go`)

## v0.6.3

- fix: key the `HasUnverifiedConcerns` fail-close on the concern's own blocker tiering (MUST-tier "must verify" / "will never fire" / "blocking" language, or a bare unexamined admission) instead of a benign-phrase whitelist — a benign "not verified (could not be cross-checked — source not in this repository)" note no longer demotes a clean `approve` to `CHANGES_REQUESTED` (false-request-changes recurrence 2026-08-24, bborbe/nuke#68, on v0.6.2; re-review posted APPROVED 5 min later)

## v0.6.2

- fix: narrow the `HasUnverifiedConcerns` fail-close to genuinely-unexamined MUST-tier concerns — a benign "not verified (… not applicable …)" note (config/docs-only change, no code to verify) no longer demotes a clean `approve` to `CHANGES_REQUESTED` (false-request-changes regression 2026-08-23, bborbe/math#18, admin-merged)

## v0.6.1

- chore: update Go to 1.27.0 and github.com/bborbe/agent to v0.82.1, github.com/bborbe/cqrs to v0.6.8, github.com/bborbe/errors to v1.5.20, github.com/bborbe/kafka to v1.25.9, github.com/bborbe/maintainer to v0.50.0, github.com/bborbe/sentry to v1.9.26, github.com/bborbe/service to v1.10.9, github.com/bborbe/time to v1.27.10, github.com/bborbe/vault-cli to v0.114.6

## v0.4.6

- chore: Fix `make precommit` on the Go 1.27 toolchain — run `gofmt -w` last in the `format` target (after golines) so its wrapping is normalized before the gofmt lint check, and bump `GOLANGCI_LINT_VERSION` v2.12.2 → v2.13.1 (fixes staticcheck `buildir` panic on Go 1.27 AST) + `ERRCHECK_VERSION` v1.10.0 → v1.20.0 (fixes `package "context" without types`) in `tools.env`

## v0.4.5

- fix: require verification of funnel findings against the actual worktree file before reporting (execution-phase prompt no longer treats over-inclusive mechanical findings as pre-confirmed)

## v0.4.4

- chore: update dependencies

## v0.4.3

- fix: allow read-only `git -C <workdir>` forms (`diff`, `log`, `show`, `status`, `ls-files`, `fetch`, `worktree`, `branch`, `rev-parse`) in the execution-phase allowlist (`pkg/factory`) so reviews that target the worktree with `-C` no longer die on `permission_denied`, and steer the execution prompt (`pkg/prompts`) to run plain `git` from the worktree cwd

## v0.4.2

- chore: bump Go 1.26.5 → 1.26.6 and update all dependencies

## v0.4.1

- chore: rebuild to pick up `bborbe/coding` v0.42.3, which gates the two `go-licensing` MUST rules on real repo visibility. The plugin is baked at image build time and frozen for the life of the tag (see `.chart-maintainer` spec 054), so a plugin fix only reaches the reviewer through a new agent image — no code change here, the rebuild *is* the delivery mechanism. Without it the bot keeps emitting `go-licensing/license-file-required` on private repos: 69 of 73 non-archived `Seibert-Data` repos carry no LICENSE by design, and one PR had to be admin-merged to get past the false positive.

## v0.4.0

- fix: bump `github.com/klauspost/compress` v1.18.6 → v1.18.7 (GO-2026-5841, out-of-bounds read in `compress/s2`). `make vulncheck` failed on master, which blocked the dark-factory preflight baseline.
- feat: add `--skip-post` flag to `cmd/run-task` that suppresses all GitHub write calls, allowing safe local review runs against third-party PRs. Findings are still written to the task file. Also adds the required nil-poster guard in `pkg/steps_review.go`'s `tryDismissHallucinated` and corrects mis-attributed CLI documentation in `CLAUDE.md`, `README.md`, and `docs/pr-post-back.md`.

## v0.3.6

- fix: code-level fail-closed gate on the funnel-failed path. When the Go-side mechanical funnel could not run (`funnel.Ran == false`) and the review model still returns `approve`, `postAndRoute` now overrides the verdict to `request-changes` (reason `mechanical funnel did not run`, recognised by `isFailClosedReason`) instead of trusting the prompt-only "you MUST NOT approve" instruction — which leaned on the same weak model this fix exists to work around. Mirrors the existing unparseable-verdict fail-close. `funnel.Ran` is threaded through `runClaude` → `postAndRoute`; tests cover both directions (funnelRan=false approve→request-changes, funnelRan=true approve preserved).

## v0.3.5

- fix: run the ast-grep mechanical funnel in the agent (Go) and inject its findings into the execution prompt, instead of steering the review model to invoke the runner. The execution prompt prescribed `ast-grep-runner.sh … > /tmp/pr-review-findings.json` — but that `>` redirect (plus the model's own `; echo EXIT:$?` and `bash -c '…'` wrappers) makes a compound command the `Bash(runner.sh:*)` allowlist entry can never match, so every runner call was denied. A weak model (MiniMax-M2.7, quant dev+prod) then concluded "funnel unavailable" and silently did a judgment-only review — dropping the entire MUST-tier mechanical pass on every PR, invisibly. Reproduced on quant dev (go-skeleton#58): runner ground truth was 6 findings; the bot posted a judgment-only review sourced from code comments, not the runner. New `pkg.FunnelRunner` diff-scopes to the PR's changed files and execs the runner deterministically; `BuildExecutionInstructions` injects the authoritative JSON (model must consume, not re-run) or, on funnel failure, a fail-closed status that forbids a silent `approve`. The runner path is removed from `factory.executionTools` (the model no longer invokes it — smaller attack surface). Because the injected findings carry PR-author-controlled strings (matched text from the diff), the runner output is validated as well-formed JSON (fail-closed on garbage / a compromised runner) and any markdown code-fence sequence is neutralised before embedding, so a crafted PR cannot break out of the prompt's ```json block and inject directives. Fixes the bypass model-independently (M2.7 or M3).

## v0.3.4

- fix: extract the verdict JSON by ```json fence boundaries instead of byte-level brace matching. `findLastJSONVerdictBlock` walked braces without string-awareness, so a stray brace or unescaped quote inside a JSON string *value* — common when the review prose describes parser code — mis-extracted the block, failed `json.Unmarshal`, and fail-closed an `approve` verdict to `request-changes` → GitHub state `CHANGES_REQUESTED` → blocked auto-merge and forced admin overrides. Observed on bborbe/github-update-go-agent#5 (valid JSON, a lone `'}'` in a string fooled the brace walker into grabbing prose) and #3 (unescaped inner `"` made the fenced block invalid JSON). New `findFencedJSONVerdictBlock` extracts the last ```json fenced block containing a `verdict` field (fence-delimited → immune to braces/quotes in string values); the brace walk survives only as a fallback for bare, unfenced JSON. When a fenced block is still invalid JSON, `recoverFencedVerdict` reads the literal `verdict` field verbatim — it can surface only the value the model actually wrote, never invent one, so it cannot flip a genuine `request-changes` to `approve`. Regression fixtures are the real #3/#5/#6 review bodies captured from the GitHub API (`pkg/testdata/`). The counter-example #6 (Dockerfile review, no braces/quotes in string values) already worked and stays `approve`.

## v0.3.3

- fix: install `python3` and `jq` in the Dockerfile alpine stage so the ast-grep mechanical funnel (`scripts/ast-grep-runner.sh`, Step 4a of `/coding:pr-review`) can run. The image shipped `ast-grep` but neither `python3` (the runner shells `python3 -c` for millisecond timestamps at lines 82/254, unconditionally under `set -euo pipefail`) nor `jq` (used throughout for JSON assembly) — so the runner died at line 82 with `python3: command not found` (exit 127) before any scan, silently skipping the entire MUST-tier mechanical rule pass on every review while judgment-tier coverage still completed. Reproduced end-to-end in an alpine:3.23 container mirroring the image packages: current state → exit 127, zero findings; `+python3 +jq` → exit 0, 66 YAMLs run, real MUST findings, `errors: []`. Surfaced on octopus dev during v0.3.2 selector-allowlist verification (`Seibert-Data/test-dev#1`).

## v0.3.2

- fix: restore real reviews under selector mode. The `/coding:pr-review` default dispatcher switched to selector mode (in-session classify+adjudicate, zero sub-agent spawns) in coding v0.22.0; the execution-phase `--allowedTools` allowlist (`factory.executionTools`) still assumed the old per-owner-dispatch model (`Task` + git only), so the review could not `Read` files, run the ast-grep mechanical funnel, or shell `jq`/`git rev-parse` — and the non-interactive container stalled, posting "I need your approval to proceed" as the review with a false `CHANGES_REQUESTED`. Expand `executionTools` with `Read`/`Grep`/`Glob`, `Bash(git rev-parse:*)`, `Bash(command -v:*)`, `Bash(jq:*)`, and the ast-grep runner's literal container path — all read-only, no network tools, so the anti-injection boundary holds. The assembled execution header now steers the model to invoke the runner/guide by literal path instead of the plugin's `$RUNNER`/`$GUIDE` shell variable (which an allowlist entry cannot match).

## v0.3.1

- fix(security): bump `golang.org/x/text` v0.38.0 → v0.40.0 to clear CVE-2026-56852 (infinite loop on invalid input) and restore a green `make precommit` baseline.

## v0.3.0

- feat: add `pr-override` task type. A trusted-author PR carrying the `override-review` label (emitted by github-pr-watcher) routes to a new code-only, single-phase override agent that posts an `APPROVE` at the PR head SHA via the new `PrPoster.PostOverrideApprove` — a fresh bot APPROVE supersedes the bot's own false-positive `CHANGES_REQUESTED` for reviewDecision, so any write-access user can merge without admin. No Claude, no clone, no container. CI status checks still apply (the label clears only the review requirement). Registered as a second task type in `CreateAgentProvider` alongside `pr-review` + `healthcheck`; `PostOverrideApprove` posts unconditionally (no autoApprove gate, no WorkDir, no prior-review dismissal), mirroring `PostLGTM`.

## v0.2.0

- fix: remove the planning-phase "no concerns → LGTM" shortcut. Planning is now pure triage: every GitHub PR advances to the execution phase for a real (checkout + deep) review that posts an earned `APPROVE`/`REQUEST_CHANGES` verdict. Previously a shallow planning pass with empty concerns posted a `COMMENT` "no concerns flagged" review without ever running the real review — a rubber-stamp that also failed to satisfy a required-approving-review merge gate (a COMMENT is not an approval). Tasks with no GitHub PR URL now escalate to `human_review` (subsumes the old non-GitHub-platform terminal case) instead of posting an LGTM. Removed the now-dead `postLGTMAndDone`/`handleEmptyPRURL`/`isGitHubPRURL`/`hasAnyPRURL`/`writePlanningVerdict` planning helpers and simplified `NewPlanningStep` (no longer takes a poster/botLogin/clock). `PrPoster.PostLGTM` is retained but deprecated.

## v0.1.3

- fix: planning-step JSON parser now tolerates conversational prose around the `## Plan` block. `parsePlanningConcerns` previously only stripped ```json fences at the very start, so any model that narrates before the fence (DeepSeek/vLLM emits e.g. "Now I have the full picture…") produced `invalid character 'N'`, failed 3× retries, and marked the review task `failed` with no verdict posted. New `extractJSONObject` locates the JSON via the first ```json/``` fenced block, else the first `{`…last `}` span. Unblocks real-diff reviews on non-Anthropic endpoints (real Anthropic emits clean JSON, so this was latent on quant).

## v0.1.2

- fix: forward `ANTHROPIC_DEFAULT_{OPUS,SONNET,HAIKU,FABLE}_MODEL` (new `--anthropic-default-*-model` args / env) into the claude subprocess env, so spawned review sub-agents (which request opus/sonnet/haiku) resolve to the configured model instead of the default `claude-sonnet-*`. Needed against non-Anthropic endpoints (DeepSeek/vLLM) where the default aliases 404 — the top-level `--model` worked but sub-agents crashed. Empty = unset (no-op on Anthropic).
- chore: bump Go 1.26.4 → 1.26.5 (GO-2026-5856); ignore unmaintained-openpgp GO-2026-5932 in `VULNCHECK_IGNORE` + `.trivyignore`.

## v0.1.1

- refactor: import the shared library from its new root module path `github.com/bborbe/maintainer` (was `github.com/bborbe/maintainer/lib`) and bump to `@v0.45.0`. The maintainer repo flattened `lib/` to its root to match the `bborbe/agent` layout. No behavior change.

## v0.1.0

- Extracted from the `bborbe/maintainer` monorepo (`agent/pr-reviewer`) into a
  standalone publish-only repository. The shared code now comes from the versioned
  `github.com/bborbe/maintainer/lib` module instead of a local `replace`. Builds and
  publishes `docker.io/bborbe/github-pr-review-agent:<version>` via `make buca`.
