---
status: completed
spec: [bug-nuke-prod-cy]
summary: Classified transient/cancellation clone failures as retryable in ensureWorktree, updated tests and CHANGELOG
execution_id: 639d8df5-f122-57e4-a8ca-593e31ccc755-exec-042-bug-nuke-prod-cy-classify-transient-retryable
dark-factory-version: dev
created: "2026-11-29T10:25:00Z"
queued: "2026-11-29T10:29:18Z"
started: "2026-11-29T10:36:27Z"
completed: "2026-11-29T10:40:26Z"
---

# Classify transient clone failures as retryable in the execution step

<summary>
- A clone that fails because the run was cancelled or a network blip occurred now routes as a retryable infrastructure failure instead of an opaque hard error.
- The controller re-triggers the task after its normal backoff, so a pod shutdown or proxy stall no longer strands the review as an unexplained failure.
- Authentication and allowlist failures keep routing to human review unchanged.
- A genuine permanent clone failure (for example, not a git repository) still fails loud rather than being retried.
- The retryable diagnostic names the repository and says it is retryable, without echoing the raw git error (which can carry a URL or credential fragment).
- The raw git error is still logged for operators, at a gated verbosity.
- The fix is recorded in the changelog so the release notes explain the change.
</summary>

<objective>
Make the execution step act on the transient classification added in the previous prompt. Today `ensureWorktree` in `pkg/steps_checkout_execution.go` treats every non-auth clone failure as a hard error and propagates it, so a context-cancelled clone (pod SIGTERM / OOM / deadline) or a transient network fault ends the task as an opaque failure with no retry signal — the operational face of `NUKE-PROD-CY`. The end state: a transient or cancellation failure is reported as a retryable step result the controller will re-drive, while permanent failures still fail loud and auth/allowlist failures still route to human review.
</objective>

<context>
Read `CLAUDE.md` for project conventions (Go 1.27, Ginkgo v2 / Gomega, Counterfeiter mocks, `github.com/bborbe/errors`, `glog` with `V(n)` gating).

Consult the coding-plugin guides (in the YOLO container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md` — `errors.Wrap`/`Wrapf`/`Is`/`As` conventions.
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md` — Ginkgo v2 / Gomega conventions.

Read these files before changing anything:
- `pkg/steps_checkout_execution.go` — `ensureWorktree` (the defect-adjacent site; currently: auth failure → `AgentStatusNeedsInput`, everything else → `errors.Wrapf` propagated as the step error). Also read `Run` for how the `(worktreePath, *agentlib.Result, error)` triple is consumed (`earlyResult` short-circuits, a non-nil error propagates).
- `pkg/steps_gh_token.go` — the package-level `failed(msg string)` and `needsInput(msg string)` helpers (`failed` = `AgentStatusFailed` = transient infra failure the controller retries; `needsInput` = `AgentStatusNeedsInput` = semantic problem routed to human review). Reuse `failed` rather than constructing `&agentlib.Result{...}` inline.
- `pkg/git/transient_failure.go` and `pkg/git/auth_failure.go` — `IsTransientGitError` (added by the previous prompt) and `IsGitAuthFailure`. `IsTransientGitError` is true for `context.Canceled`/`context.DeadlineExceeded`, `net.Error`, and known transient git stderr fragments; false for auth failures and nil.
- `pkg/steps_checkout_execution_test.go` — the `Describe("Run", ...)` block: the auth-failure specs (NeedsInput, GH_TOKEN hint, token non-leakage) and the existing "when EnsureWorktree fails with a non-auth error" spec (`"Could not resolve host"` currently expects the error to propagate) and the "clone failed: network error" spec (a synthetic, unclassified error that currently propagates).
- `agentlib.AgentStatus` semantics (from `github.com/bborbe/agent`): `AgentStatusFailed` = "transient infrastructure failure, controller retries"; `AgentStatusNeedsInput` = "semantic problem in the task body, retrying won't help, routed to human_review".

The previous prompt (numbered before this one) added `git.IsTransientGitError` and made `cloneBare`/`runGitCmd`/`worktree-add` wrap the real exec/context cause, so `errors.Is(err, context.Canceled)` works through `EnsureWorktree`'s returned error. This prompt consumes that.
</context>

<requirements>
1. **Add a transient branch to `ensureWorktree`.** In `pkg/steps_checkout_execution.go`, keep the auth-failure branch first and unchanged, then add a transient branch before the final fallthrough:

   ```go
   if git.IsTransientGitError(err) {
       glog.V(2).Infof(
           "clone transient failure repo=%s ref=%s task_id=%s err=%v",
           repoKey, ref, taskID, err,
       )
       return "", failed(fmt.Sprintf(
           "execution step: clone failed for %s: transient git failure (retryable) — controller will retry",
           repoKey,
       )), nil
   }
   ```

   The final `return "", nil, errors.Wrapf(ctx, err, "ensure worktree repo=%s ref=%s task_id=%s", repoKey, ref, taskID)` stays as the path for genuine permanent failures. Order matters: `IsGitAuthFailure` must be checked first (auth is never transient — the classifier already excludes it, but the auth message is more specific and must win), then `IsTransientGitError`, then the fallthrough.

   Do NOT echo `err.Error()` in the retryable message — like the auth-failure path, the raw git error can carry a URL or credential fragment. The raw error goes only to the `glog.V(2)` line.

2. **Update the `ensureWorktree` doc comment** to describe the three outcomes: NeedsInput on auth failure (no raw error in the message), a retryable `AgentStatusFailed` result on a transient failure (controller re-drives), and a wrapped error for all other clone failures.

3. **Tests — update and add in `pkg/steps_checkout_execution_test.go`.** Drive each case through `step.Run` with the existing fake `repoManager` (`repoManager.EnsureWorktreeReturns(...)`), following the surrounding specs.
   - **Update** the existing "when EnsureWorktree fails with a non-auth error" spec (the `"Could not resolve host"` error): it must now assert `runErr` is nil and `result.Status == agentlib.AgentStatusFailed` (retryable), not that the error propagates. Keep the same injected error string so it exercises the classifier's DNS fragment.
   - **Keep** the existing "clone failed: network error" spec as the unclassified/permanent case: that synthetic string is not a transient fragment and not a context error, so it must still propagate `(nil, runErr)`. If the spec's name now reads as ambiguous, rename it to "when EnsureWorktree fails with an unclassified error" and keep its assertions.
   - **Add** a context-cancellation spec: `repoManager.EnsureWorktreeReturns("", fmt.Errorf("ensure bare clone failed: %w", context.Canceled))` → `Run` returns nil `runErr`, `result.Status == agentlib.AgentStatusFailed`, and `result.Message` contains `"retryable"` and the `repoKey` (`github.com/bborbe/trading` for the standard fixture URL).
   - **Add** a token non-leakage spec for the transient path: inject a distinctive fake token inside a transient error (e.g. `fmt.Errorf("... Could not resolve host: %s.example ...", fakeToken)`) and assert `result.Message` does NOT contain `fakeToken`, mirroring the existing auth-failure non-leakage spec.
   - **Keep** the existing permanent-failure coverage: add (or keep) a case with a non-transient, non-auth error such as `"fatal: not a git repository"` asserting it still propagates `(nil, runErr)` — proving the new branch does not over-classify.
   - **Keep** all existing auth-failure specs (NeedsInput, host/owner/repo in message, GH_TOKEN hint, token non-leakage) green and unchanged.

4. **Add the changelog entry.** `docs/dod.md` requires a `CHANGELOG.md` entry under `## Unreleased`; that section does not exist yet (`CHANGELOG.md` runs from the preamble straight to `## v0.23.3`). Create `## Unreleased` below the preamble block and above `## v0.23.3` (never between the `# Changelog` title and the preamble), with one `fix:` bullet covering: git clone/fetch failures now carry their real cause (context cancellation included) instead of an opaque error; transient clone/fetch failures are retried a bounded number of times with backoff; and the execution step classifies a transient/cancellation clone failure as a retryable infrastructure failure (controller re-drives) instead of a hard failure. Name the Sentry issue `NUKE-PROD-CY` in the bullet.

5. **Self-check before finishing.** Re-run the verification commands below and confirm they pass; walk each requirement against the diff.
</requirements>

<constraints>
- Escalation over guessing: a transient/cancellation clone failure is retryable (`AgentStatusFailed`, controller re-drives); a genuine permanent clone failure still propagates as a step error; auth/allowlist failures stay `NeedsInput`/human_review. Never auto-advance a task that could not clone.
- The retryable diagnostic must not echo the raw git error (credential/URL leakage) — log it at `glog.V(2)` only.
- `github.com/bborbe/errors` with context wrapping — no `fmt.Errorf`, no bare `return err` in non-test code.
- Logging via `glog` with `V(n)`-gated `Info` lines only.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
- Do not change the `RepoManager` interface, `NewCheckoutExecutionStep`'s signature, or any step name.
</constraints>

<verification>
- `make precommit` — must pass (fmt, generate, test, lint, vet, vuln, license).
- `go test ./pkg/... -count=1` — must pass, including the updated and new `ensureWorktree` routing specs.
- `grep -n 'git.IsTransientGitError' pkg/steps_checkout_execution.go` — prints the new branch.
- `grep -n '^## Unreleased' CHANGELOG.md` — prints exactly one line, above `## v0.23.3`.
</verification>
