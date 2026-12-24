# Definition of Done

After completing your implementation, review your own changes against each criterion below. These are quality checks you perform by inspecting your work — not commands to run (linting and tests already ran via `testCommand`). Report any unmet criterion as a blocker.

## Code Quality

- Exported types, functions, and interfaces have doc comments
- Error handling uses `github.com/bborbe/errors` with context wrapping — no `fmt.Errorf`, no bare `return err`
- No debug output (`fmt.Print*`, `println`) — use `glog` with `V(n)`-gated `Info` lines
- Factory functions are pure composition — no conditionals, no I/O, no `context.Background()`
- Follow the Interface → Constructor → Struct → Method pattern
- `context.Context` is threaded through every IO call; no `context.Background()` outside `main`/tests

## Review-Posting Safety (load-bearing — this agent writes to other people's PRs)

- The posted review event is `APPROVE`/`REQUEST_CHANGES` per the verdict alone — `mapVerdictAndSummary` never emits `COMMENT` (spec 060: a `COMMENTED` review does not satisfy branch protection). `prReviewer.autoApprove` is read but does not gate the posted event; never re-introduce a `COMMENT` demotion
- The `pr-override` path (`PostOverrideApprove`) is the one deliberate exception and posts unconditionally for exactly two producers: the trusted-author label (no `override_reason`) and `override_reason: trivial-bot-bump`. An unknown `override_reason` must post nothing. Do not add a further reason without an operator decision — the `trivial-bot-bump` producer was added by operator decision 2026-10-23
- Clones are throwaway scratch dirs at the PR head, cleaned up after the run; no writes back to the cloned repo
- `REPO_ALLOWLIST` is honored — a PR outside the allowlist is refused, never reviewed
- A `COMMENT` review carrying no verdict is permitted only for the existing comment-only paths — `postHallucinationComment` (the comment-after-dismiss path) and the deprecated `PostLGTM` — plus the failure marker and the superseded notice. The failure marker is a best-effort `COMMENT` naming a run that ended without a posted verdict — a failed post, a no-review skip, or a soft-budget expiry in the planning, execution or ai_review phase; a lock-lost run posts no failure marker of any kind (the lock check gates `PostFailureMarker` too), and the marker never carries a verdict, never changes routing, phase or status, and is **not** a demotion of the verdict path — it does not touch `mapVerdictAndSummary`. The superseded notice is a best-effort `COMMENT` naming the ref a review ran against and the head that replaced it; it is best-effort, carries no verdict, never changes routing/phase/status, and is **not** a demotion of the verdict path either. Every verdict-bearing post keeps the `APPROVE` / `REQUEST_CHANGES` contract above.

## Testing

- New code has good test coverage (target >= 80%)
- Changes to existing code have tests covering at least the changed behavior
- Tests use Ginkgo v2 / Gomega with Counterfeiter mocks (`mocks/` dir)
- LLM-dependent steps are tested with a fake runner returning canned verdicts — no live Claude calls in tests
- Verdict-parsing changes update the verdict tests (`pkg/verdict.go` / `pkg/prompts/`)

## Build

- `make precommit` passes (fmt, generate, test, lint, vet, vuln, license)
- No `exclude` or `replace` directives in `go.mod` (break remote install of the shared `github.com/bborbe/maintainer` lib)
- The image still builds: `VERSION=vX.Y.Z make buca` produces `docker.io/bborbe/github-pr-review-agent:vX.Y.Z` (only when a runtime change warrants a manual check)

## Documentation

- README.md is updated if the change affects run modes, configuration, or review/verdict behavior
- CHANGELOG.md has an entry under `## Unreleased`. If that section does not exist yet, create it **below** the preamble block and **above** the newest `## vX.Y.Z` section — never between the `# Changelog` title and the preamble. The final order is always: `# Changelog` → preamble → `## Unreleased` → `## vX.Y.Z` (newest first)
