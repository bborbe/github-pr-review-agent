---
status: completed
approved: "2026-11-29T10:08:17.566297912Z"
generating: "2026-11-29T10:10:22Z"
prompted: "2026-11-29T10:21:56Z"
verifying: "2026-11-29T10:40:26Z"
completed: "2026-11-29T10:40:34Z"
---

## Summary

Sentry issue `NUKE-PROD-CY` is a real bug in `bborbe/github-pr-review-agent` at `pkg/git/repo_manager.go:138`, filed automatically by the sentry-fix-agent from the High/High real bug deep verdict — that verdict is the approval gate, so this spec is approved rather than drafted.

## Problem

pkg/git/repo_manager.go:138 cloneBare discards cmd.Run()'s error and ctx.Err(), so a context-cancelled git clone of bborbe/nuke (pod SIGTERM/deadline, OOM, or proxy stall) is rethrown as an opaque errors.dataError with no cause and no retry.

## Reproduction

The implicated source location from the deep verdict is `pkg/git/repo_manager.go:138` in `bborbe/github-pr-review-agent` (resolution rule: `candidate position 1 (bborbe/github-pr-review-agent)`), Sentry issue `NUKE-PROD-CY`.

## Recommended Fix

Wrap the exec/context error in cloneBare/runGitCmd/worktree-add, classify context.Canceled/DeadlineExceeded as retryable or NeedsInput instead of a hard dataError, and add a bounded backoff retry for transient clone/fetch failures.
