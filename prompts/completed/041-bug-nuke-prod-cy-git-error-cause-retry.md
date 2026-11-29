---
status: completed
spec: [bug-nuke-prod-cy]
summary: Added IsTransientGitError, a cause-preserving runCmd helper, and a bounded runGitWithRetry that retries transient clone/fetch failures (never past a cancelled context), with classifier/retry/cause-chain tests and a CHANGELOG entry.
execution_id: 639d8df5-f122-57e4-a8ca-593e31ccc755-exec-041-bug-nuke-prod-cy-git-error-cause-retry
dark-factory-version: dev
created: "2026-11-29T10:25:00Z"
queued: "2026-11-29T10:26:12Z"
started: "2026-11-29T10:26:13Z"
completed: "2026-11-29T10:36:26Z"
---

# Wrap git exec/context errors and retry transient clone/fetch failures

<summary>
- A context-cancelled or deadline-exceeded git clone/fetch now surfaces the real cause, so an error handler can tell a pod shutdown from a genuine clone failure.
- The underlying process error is no longer discarded: callers can ask whether a failure was a cancellation or a transient network fault.
- A new classifier reports which git failures are worth retrying (cancellations, DNS/timeout/connection errors) and which are not.
- Transient clone and fetch failures are retried a bounded number of times with a short backoff before giving up.
- A retry never happens once the run's context is done, so a terminating pod stops promptly instead of sleeping.
- A retry of a clone starts from a clean directory, so a partial first attempt cannot poison the second.
- Authentication failures and malformed-URL failures keep their current non-retryable treatment.
- The clone, fetch, and worktree-add error messages keep the git stderr text operators rely on today.
</summary>

<objective>
Make the git layer in `pkg/git` classify and survive transient failures. Today `cloneBare` discards `cmd.Run()`'s error and `ctx.Err()` and returns an opaque error, so a context-cancelled clone of `bborbe/nuke` (pod SIGTERM, OOM, deadline, or proxy stall) reaches Sentry as `NUKE-PROD-CY` — an opaque `errors.dataError` with no cause and no retry. The end state: every git exec failure carries its real cause in the error chain, transient clone/fetch failures are retried a bounded number of times, and a cancellation is recognisable to the caller.
</objective>

<context>
Read `CLAUDE.md` for project conventions (Go 1.27, Ginkgo v2 / Gomega, `github.com/bborbe/errors` with context wrapping — no `fmt.Errorf`, no bare `return err`, `glog` with `V(n)` gating).

Consult the coding-plugin guides (in the YOLO container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md` — `errors.Wrap`/`Wrapf`/`Is`/`As` conventions.
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md` — Ginkgo v2 / Gomega conventions.

Read these files before changing anything:
- `pkg/git/repo_manager.go` — the defect site. `cloneBare` (~line 127), `runGitCmd` (~line 209), `EnsureBareClone` (the fetch branch), `EnsureWorktree` (the `worktree add` branch), `cmdEnv`, and the `RepoManager` interface. Note every exec site builds a `*exec.Cmd`, sets `cmd.Env = r.cmdEnv()` and `cmd.Stderr = &stderr`, then discards `cmd.Run()`'s error and formats only stderr.
- `pkg/git/auth_failure.go` — the exemplar for a package-level error classifier (`IsGitAuthFailure`) and its substring-list trade-off comment. Mirror its shape.
- `pkg/git/auth_failure_test.go` — the `DescribeTable` test style for a classifier.
- `pkg/git/repo_manager_test.go` — `newTestOrigin`, the `EnsureBareClone` / `EnsureWorktree` / `cmdEnv` specs, and the Ginkgo/Gomega conventions.
- `pkg/git/export_test.go` — the `CmdEnv` internal-export hook pattern (`package git`, not `git_test`).
- `pkg/githubposter/retry.go` — the existing bounded-retry/backoff style in this repo (`retryCall`, `retryBaseDelay`, jitter, the `ctx.Done()` select arm). Follow its spirit: bounded attempts, short backoff, never sleep past a cancelled context.
- `vendor` is not committed in this repo; `github.com/bborbe/errors` (`Wrap`, `Wrapf`, `Errorf`, `Is`, `As`) is the error library.

Error-library facts (verified): `github.com/bborbe/errors.Wrap`/`Wrapf` wrap the underlying error through `github.com/pkg/errors`, so `errors.Is(wrapped, target)` (which delegates to stdlib `errors.Is`) traverses the chain. `errors.Wrapf(ctx, nil, ...)` returns nil — never pass a nil cause when you intend to return a non-nil error.
</context>

<requirements>
1. **Add the transient-failure classifier.** Create `pkg/git/transient_failure.go` (package `git`) with an exported function mirroring `IsGitAuthFailure`:

   ```go
   // IsTransientGitError reports whether err is a git failure worth retrying:
   // a context cancellation/deadline, a network-level error, or a known
   // transient git stderr fragment. Returns false for nil, and false for a git
   // authentication failure (callers check IsGitAuthFailure first).
   func IsTransientGitError(err error) bool
   ```

   Evaluation order inside the function:
   - `err == nil` → `false`.
   - `errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)` → `true` (use `github.com/bborbe/errors.Is`).
   - `errors.As(err, &netErr)` for `var netErr net.Error` → `true` (use `github.com/bborbe/errors.As`; add `net` to imports).
   - `IsGitAuthFailure(err)` → `false` (auth is never retried; this keeps the two classifiers mutually exclusive).
   - Otherwise, return `true` iff `err.Error()` contains one of a package-level `transientGitSubstrings` slice. Include at least these real git stderr fragments: `"Could not resolve host"`, `"Temporary failure in name resolution"`, `"Connection timed out"`, `"Connection reset"`, `"Connection refused"`, `"unable to connect"`, `"early EOF"`, `"RPC failed"`, `"The remote end hung up"`, `"unexpected disconnect"`, `"TLS handshake timeout"`, `"index-pack failed"`, `"Operation timed out"`, `"502 Bad Gateway"`, `"503 Service Unavailable"`, `"504 Gateway Timeout"`, `"429"`. Keep the list in a documented slice with a trade-off comment like `auth_failure.go`'s — substring matching is brittle; the slice is the interim contract.
   - Do NOT add generic phrases like `"network error"` or `"clone failed"` — the classifier keys on real git output, not synthetic test strings.

2. **Add a shared exec helper that preserves the cause.** In `pkg/git/repo_manager.go`, add an unexported method:

   ```go
   // runCmd runs cmd with the allowlisted git env, capturing stderr, and wraps a
   // failure with the underlying exec error — or the context cause when the
   // context is done — so errors.Is(err, context.Canceled/DeadlineExceeded)
   // works through the returned chain. label names the git subcommand.
   func (r *repoManager) runCmd(
       ctx context.Context,
       cmd *exec.Cmd,
       stderr *bytes.Buffer,
       label string,
   ) error
   ```

   Behavior: set `cmd.Env = r.cmdEnv()` and `cmd.Stderr = stderr`; run `cmd.Run()`; on error, choose the cause as `ctx.Err()` when non-nil else the exec error, then `return errors.Wrapf(ctx, cause, "git %s: %s", label, strings.TrimSpace(stderr.String()))`. On success return nil. This is the single place the cause is threaded; every exec site below routes through it.

3. **Add a bounded retry helper.** In `pkg/git/repo_manager.go`, add:

   ```go
   // runGitWithRetry runs attempt up to maxAttempts times. It retries only when
   // the attempt error is transient (IsTransientGitError) AND the context is
   // still live; between attempts it waits baseDelay * 2^(attempt-1), selecting
   // on ctx.Done() so a cancellation aborts the wait immediately. It returns the
   // last error (nil on success).
   func runGitWithRetry(
       ctx context.Context,
       label string,
       maxAttempts int,
       baseDelay time.Duration,
       attempt func() error,
   ) error
   ```

   Contract:
   - Always run the first attempt. If it returns nil, return nil.
   - After a failed attempt: if `ctx.Err() != nil` return that error immediately (no retry, no wait); if `!IsTransientGitError(err)` return it immediately (no retry); if this was the last allowed attempt, return it.
   - Otherwise wait `baseDelay << (attemptIndex-1)` (exponential; e.g. `baseDelay` then `2*baseDelay`) via a `select` on `<-ctx.Done()` (return the last error on cancellation) and `<-time.After(delay)`.
   - Log each retry with `glog.V(2).Infof` naming the label, attempt number, delay, and the last error.
   - `maxAttempts <= 1` means a single attempt.
   - Add `const gitRetryMaxAttempts = 3` and `const gitRetryBaseDelay = 2 * time.Second` (both compile as constants; `time.Second` is a typed constant), plus a small method `func (r *repoManager) withRetry(ctx context.Context, label string, attempt func() error) error` that calls `runGitWithRetry(ctx, label, gitRetryMaxAttempts, gitRetryBaseDelay, attempt)`. Add `time` to imports.

4. **Route `cloneBare` through the helper and retry on transient failures.** Rewrite `cloneBare` so the parent-dir `MkdirAll` stays outside the retry, and the clone runs inside `r.withRetry(ctx, "clone --bare", func() error { ... })`. Inside the closure, BEFORE building the command, call `os.RemoveAll(barePath)` so a retry starts clean (git refuses a non-empty target); wrap a removal failure with `errors.Wrapf`. Build the same `git clone --bare <cloneURL> <barePath>` command as today, keep the existing `// #nosec G204` comment on it, capture stderr into a `bytes.Buffer`, and `return r.runCmd(ctx, cmd, &stderr, "clone --bare")`. Return the bare path on success, the wrapped error on failure. The message for a failure becomes `git clone --bare: <stderr>` with the cause chained (previously `errors.Errorf(ctx, "git clone --bare: %s", ...)`).

5. **Route the fetch branch through the helper.** In `EnsureBareClone`, the "Valid bare repo: fetch updates" branch must become:

   ```go
   if err := r.withRetry(ctx, "fetch", func() error {
       return r.runGitCmd(ctx, barePath, "fetch", "--prune", "origin")
   }); err != nil {
       return "", errors.Wrap(ctx, err, "git fetch failed")
   }
   ```

   Leave the `rev-parse --git-dir` validity check (the half-clone path) un-retried — a failure there means a half-clone and is handled by remove-and-re-clone, not retry.

6. **Route `runGitCmd` and the worktree-add through `runCmd`.** `runGitCmd` keeps its signature `(ctx, repoPath string, args ...string) error` but builds the command and returns `r.runCmd(ctx, cmd, &stderr, args[0])`. In `EnsureWorktree`, the `git ... worktree add ...` branch builds the same command as today, keeps its `// #nosec G204` comment, and returns `r.runCmd(ctx, cmd, &stderr, "worktree add")` on failure. Do NOT retry worktree-add (it is a local operation; only clone and fetch are retried). Leave `PruneAllWorktrees` unchanged.

7. **Expose the retry helper for deterministic tests.** In `pkg/git/export_test.go` (package `git`), add a hook so an external test can drive the loop with an explicit attempt count and delay (no real network, no real sleep):

   ```go
   // RunGitWithRetryForTest exposes runGitWithRetry so the retry loop can be
   // exercised deterministically (explicit attempt count and delay).
   func RunGitWithRetryForTest(
       ctx context.Context,
       label string,
       maxAttempts int,
       baseDelay time.Duration,
       attempt func() error,
   ) error
   ```

   It returns `runGitWithRetry(...)`. Add the `context` and `time` imports.

8. **Tests — classifier.** Create `pkg/git/transient_failure_test.go` (package `git_test`, matching `auth_failure_test.go`). Use `DescribeTable`:
   - `IsTransientGitError` returns true for: a plain `context.Canceled`; a `context.DeadlineExceeded`; a wrapped cancellation `fmt.Errorf("git clone: %w", context.Canceled)`; a `&net.DNSError{Err: "no such host", Name: "example.invalid", IsNotFound: true}`; `"git clone --bare: ... Could not resolve host: github.com"`; `"... Connection timed out"`; `"... early EOF"`; `"... The remote end hung up unexpectedly"`; `"... 503 Service Unavailable"`.
   - Returns false for: nil; `"fatal: not a git repository"`; `"invalid ref: -bad"`; an auth failure message (`"fatal: could not read Username for 'https://github.com'"`) — proving the auth exclusion; `"some other error"`.
   Use stdlib `"errors"` (`errors.New`) and `"fmt"` for the wrapped case, consistent with `auth_failure_test.go`.

9. **Tests — retry loop and cause chain.** Extend `pkg/git/repo_manager_test.go`:
   - **Retry loop** via `git.RunGitWithRetryForTest` with `baseDelay = 0`:
     - a closure that returns a transient error on attempts 1 and 2 and nil on attempt 3 → returns nil and the closure was invoked exactly 3 times;
     - a closure that returns a non-transient error (`"fatal: not a git repository"`) → returns that error and is invoked exactly once;
     - an already-cancelled `ctx` with a closure returning `context.Canceled` → returns a non-nil error and is invoked exactly once (no retry on a done context);
     - cancellation during the wait: `baseDelay = time.Hour`, cancel the context from a goroutine shortly after the first attempt (signal via a channel from inside the closure), assert the call returns well within a second (e.g. under 5s) with a non-nil error and only one invocation — proving the wait selects on `ctx.Done()` instead of sleeping the full delay. Do not assert exact wall-clock timing beyond an upper bound.
   - **Cause chain through `cloneBare`**: with a `context.WithCancel(context.Background())` that is cancelled before the call, `manager.EnsureBareClone(ctx, origin.URL)` must return an error for which `errors.Is(err, context.Canceled)` is true (import `github.com/bborbe/errors` for `Is`). This proves `cloneBare` → `runCmd` threads the context cause into the returned chain. Because the context is already done, the retry loop must NOT sleep — the test must complete quickly.
   Do not add network-dependent tests (no `.invalid` DNS lookups, no live remotes); the retry loop and cause chain above are the boundary tests.

10. **Self-check before finishing.** Re-run the verification commands below and confirm they pass; walk each requirement above against the diff. Confirm no `fmt.Errorf` and no bare `return err` were introduced in non-test code.
</requirements>

<constraints>
- Go 1.27, `github.com/bborbe/errors` with context wrapping — no `fmt.Errorf`, no bare `return err` in non-test code.
- Logging via `glog` with `V(n)`-gated `Info` lines only.
- Do not change the `RepoManager` interface, `NewRepoManager`'s signature, or `cmdEnv`'s behavior — call sites in `main.go` and `pkg/factory/runner.go` must keep compiling unchanged.
- Keep the existing `// #nosec G204` comments on every exec site that carries one; do not widen command construction beyond what is there.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
- Escalation over guessing: if a behavior here is ambiguous, prefer the conservative option (retry fewer things, never sleep past a cancelled context).
</constraints>

<verification>
- `make precommit` — must pass (fmt, generate, test, lint, vet, vuln, license).
- `go test ./pkg/git/... -count=1` — must pass, including the new classifier, retry-loop, and cause-chain specs.
- `! grep -q 'errors.Errorf(ctx, "git clone --bare: %s"' pkg/git/repo_manager.go` — the opaque stderr-only clone error is gone.
- `grep -n 'func IsTransientGitError' pkg/git/transient_failure.go` — prints the classifier.
- `grep -n 'func runGitWithRetry' pkg/git/repo_manager.go` — prints the retry helper.
</verification>
