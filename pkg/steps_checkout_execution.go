// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
	libmetrics "github.com/bborbe/agent/metrics"
	"github.com/bborbe/errors"
	"github.com/bborbe/github-pr-review-agent/pkg/citations"
	"github.com/bborbe/github-pr-review-agent/pkg/git"
	"github.com/bborbe/github-pr-review-agent/pkg/prompts"
	"github.com/bborbe/github-pr-review-agent/pkg/security"
	libtime "github.com/bborbe/time"
	"github.com/golang/glog"

	prurl "github.com/bborbe/maintainer/prurl"
	repoallowlist "github.com/bborbe/maintainer/repoallowlist"
)

// githubPRURLPattern matches a GitHub PR URL in arbitrary text.
var githubPRURLPattern = regexp.MustCompile(`https://github\.com/[^/\s]+/[^/\s]+/pull/\d+`)

// checkoutExecutionStep is the execution phase step that checks out the
// target ref as an on-disk worktree and runs Claude against the real files.
type checkoutExecutionStep struct {
	repoManager     git.RepoManager
	claudeConfigDir claudelib.ClaudeConfigDir
	agentDir        claudelib.AgentDir
	model           claudelib.ClaudeModel
	env             map[string]string
	allowedTools    claudelib.AllowedTools
	reviewMode      string
	repoAllowlist   []string
	prPoster        PrPoster // nil = skip posting
	funnelRunner    FunnelRunner
	// securityScanner runs the security pass's Step 7 dependency scan in Go.
	// nil disables the security section entirely (the pre-security behaviour).
	securityScanner security.Scanner
	// citationValidator drops findings whose provenance does not resolve. nil
	// leaves the funnel findings unvalidated.
	citationValidator citations.Validator
	currentDateTime   libtime.CurrentDateTimeGetter
	runner            claudelib.ClaudeRunner // nil = build a fresh runner in runClaude (production)
	maxDuration       libtime.Duration       // soft REVIEW_MAX_DURATION budget per claude run
	prState           PRStateClient
	chunkConfig       ReviewChunkConfig // thresholds deciding whether the review is chunked
	// checkBeforeChunkFn is the pre-chunk seam body. nil in production — the
	// per-call prStateWatch is the production mid-run check, so nothing fills
	// this; tests install a spy through SetCheckBeforeChunkForTest.
	checkBeforeChunkFn func(ctx context.Context, md *agentlib.Markdown) *agentlib.Result
	pollInterval       libtime.Duration // mid-run PR-state poll; <= 0 disables the watch
	// usage records what the self-built runner spends. Nil means no recording,
	// which is what every test wants; production supplies it so the execution
	// phase — the bulk of the token spend — is measured like the others.
	usage libmetrics.JobMetrics
}

// NewCheckoutExecutionStep constructs the execution-phase step that wires
// RepoManager checkout into the Claude runner working directory. runner is
// nil in production (runClaude builds a fresh ClaudeRunner); tests inject a
// fake. maxDuration is the soft REVIEW_MAX_DURATION budget enforced on the
// claude run; expiry routes to human_review. prState queries the live GitHub
// PR state so a merged/closed/superseded PR short-circuits before any work.
// chunkConfig carries the chunking thresholds; at or below the engage
// threshold the review runs once, unscoped. pollInterval is how often a
// running claude call re-reads the PR state; a merged/closed/superseded PR
// cancels the call mid-run. A pollInterval <= 0 disables the mid-run watch.
func NewCheckoutExecutionStep(
	repoManager git.RepoManager,
	claudeConfigDir claudelib.ClaudeConfigDir,
	agentDir claudelib.AgentDir,
	model claudelib.ClaudeModel,
	env map[string]string,
	allowedTools claudelib.AllowedTools,
	reviewMode string,
	repoAllowlist []string,
	prPoster PrPoster,
	funnelRunner FunnelRunner,
	currentDateTime libtime.CurrentDateTimeGetter,
	runner claudelib.ClaudeRunner,
	maxDuration libtime.Duration,
	prState PRStateClient,
	chunkConfig ReviewChunkConfig,
	pollInterval libtime.Duration,
	usage libmetrics.JobMetrics,
	options ...CheckoutExecutionOption,
) agentlib.Step {
	step := &checkoutExecutionStep{
		pollInterval:    pollInterval,
		repoManager:     repoManager,
		claudeConfigDir: claudeConfigDir,
		agentDir:        agentDir,
		model:           model,
		env:             env,
		allowedTools:    allowedTools,
		reviewMode:      reviewMode,
		repoAllowlist:   repoAllowlist,
		prPoster:        prPoster,
		funnelRunner:    funnelRunner,
		currentDateTime: currentDateTime,
		runner:          runner,
		maxDuration:     maxDuration,
		prState:         prState,
		chunkConfig:     chunkConfig,
		usage:           usage,
	}
	for _, option := range options {
		option(step)
	}
	return step
}

// CheckoutExecutionOption configures optional collaborators on the execution
// step without changing the constructor's positional signature.
type CheckoutExecutionOption func(*checkoutExecutionStep)

// WithSecurity enables the security pass: the Step 7 dependency scan and the
// citation validator, both run in Go. A nil scanner leaves the security section
// off entirely; a nil validator leaves the funnel findings unvalidated.
func WithSecurity(scanner security.Scanner, validator citations.Validator) CheckoutExecutionOption {
	return func(step *checkoutExecutionStep) {
		step.securityScanner = scanner
		step.citationValidator = validator
	}
}

// Name implements agentlib.Step.
func (s *checkoutExecutionStep) Name() string { return "pr-execute" }

// checkBeforeChunk is the single pre-chunk seam. A concurrent fan-out has no
// "between chunks" moment, so the dispatcher calls this exactly once per
// chunk, from its own goroutine, immediately before that chunk starts and
// before its concurrency slot is filled. nil means continue; a non-nil Result
// aborts the whole review with it: no further chunk starts, the in-flight
// chunks are cancelled, and the step returns this result after every chunk
// goroutine has exited.
//
// Nothing fills this in production: the mid-run PR-state check it was opened for
// now runs per claude call (prStateWatch, wired in runOneChunk), which also
// catches a HEAD move mid-call — something a per-chunk boundary cannot see. The
// seam is a test-only hook today; if a future check needs a chunk boundary it
// belongs here rather than in the loop.
func (s *checkoutExecutionStep) checkBeforeChunk(
	ctx context.Context,
	md *agentlib.Markdown,
) *agentlib.Result {
	if s.checkBeforeChunkFn == nil {
		return nil
	}
	return s.checkBeforeChunkFn(ctx, md)
}

// ShouldRun always returns true. Idempotency for the "## Review already
// present" case is enforced inside Run (skip clone+claude, publish
// NextPhase=ai_review). Returning false here would skip the routing too and
// the phase would silently short-circuit to done — same failure mode as the
// trading#136 incident in planning.
func (s *checkoutExecutionStep) ShouldRun(_ context.Context, _ *agentlib.Markdown) (bool, error) {
	return true, nil
}

// preFlightPRState runs the live PR-state check and returns a terminal
// Result when the PR already merged/closed/superseded (review moot),
// nil when phase work should proceed.
func (s *checkoutExecutionStep) preFlightPRState(
	ctx context.Context,
	md *agentlib.Markdown,
) (*agentlib.Result, error) {
	return prStateCheck(ctx, md, s.prState)
}

// ensureWorktree clones the target ref via the repo manager. Returns a
// (worktreePath, nil) on success; a NeedsInput Result when git reports an
// auth failure (the raw git error is intentionally NOT included — it could
// echo credential-bearing strings; operators dig into pod logs at glog v(2)
// for the raw git stderr); and a wrapped error for all other clone
// failures, which the caller propagates as a step error.
func (s *checkoutExecutionStep) ensureWorktree(
	ctx context.Context,
	repoKey, cloneURL, ref, taskID string,
) (string, *agentlib.Result, error) {
	worktreePath, err := s.repoManager.EnsureWorktree(ctx, cloneURL, ref, taskID)
	if err == nil {
		return worktreePath, nil, nil
	}
	if git.IsGitAuthFailure(err) {
		glog.V(2).
			Infof("clone auth failure repo=%s ref=%s task_id=%s err=%v", repoKey, ref, taskID, err)
		return "", &agentlib.Result{
			Status: agentlib.AgentStatusNeedsInput,
			Message: fmt.Sprintf(
				"execution step: clone failed for %s: authentication required (set GH_TOKEN and re-trigger)",
				repoKey,
			),
		}, nil
	}
	return "", nil, errors.Wrapf(
		ctx,
		err,
		"ensure worktree repo=%s ref=%s task_id=%s",
		repoKey,
		ref,
		taskID,
	)
}

// advanceIfAlreadyReviewed returns a Done+NextPhase=ai_review result when a
// previous trigger already produced ## Review (typical retrigger case after
// the controller resets trigger_count). nil means "no shortcut — do the full
// clone+claude+post flow".
func (s *checkoutExecutionStep) advanceIfAlreadyReviewed(md *agentlib.Markdown) *agentlib.Result {
	if _, exists := md.FindSection("## Review"); !exists {
		return nil
	}
	glog.V(2).Infof("execution: ## Review already present — advancing to ai_review")
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: "ai_review",
	}
}

// Run handles two paths:
//   - ## Review already present → publish NextPhase=ai_review without
//     re-cloning or re-running claude (the previous trigger already produced
//     the review body; advance the phase so ai_review consumes it).
//   - ## Review missing → clone the worktree, run claude in it, write
//     ## Review, post the review comment, route.
func (s *checkoutExecutionStep) Run(
	ctx context.Context,
	md *agentlib.Markdown,
) (*agentlib.Result, error) {
	if result, err := s.preFlightPRState(ctx, md); err != nil || result != nil {
		return result, err
	}

	if result := s.advanceIfAlreadyReviewed(md); result != nil {
		return result, nil
	}

	cloneURL, ref, taskID, baseRef, missingResult := extractRequiredFrontmatter(md)
	if missingResult != nil {
		return missingResult, nil
	}

	// Pre-parse clone_url for allowlist + auth-failure diagnostics; a parse
	// failure is a hard error — no clone can proceed.
	parts, parseErr := git.ParseCloneURLParts(ctx, cloneURL)
	if parseErr != nil {
		return &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: fmt.Sprintf("execution step: failed to parse clone_url: %v", parseErr),
		}, nil
	}
	repoKey := parts.Host + "/" + parts.Owner + "/" + parts.Repo

	if result := s.checkAllowlist(ctx, cloneURL); result != nil {
		return result, nil
	}

	worktreePath, earlyResult, err := s.ensureWorktree(ctx, repoKey, cloneURL, ref, taskID)
	if earlyResult != nil {
		return earlyResult, nil
	}
	if err != nil {
		return nil, err
	}

	// Run the deterministic mechanical funnel ourselves and inject its findings
	// into the execution prompt. The review model must never be relied on to
	// invoke the funnel — under the fixed allowlist it wraps the runner in
	// non-matching forms, gets denied, and silently drops the MUST-tier pass.
	var funnel FunnelResult
	if s.funnelRunner != nil {
		funnel, err = s.funnelRunner.Run(ctx, worktreePath, baseRef)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "run mechanical funnel base_ref=%s", baseRef)
		}
	}

	sec := s.buildSecurityInput(ctx, worktreePath, &funnel)
	return s.runReview(ctx, md, worktreePath, baseRef, funnel, sec)
}

// buildSecurityInput runs the security pass's Step 7 dependency scan and the
// citation validator, both in Go: the review's fixed tool allowlist can express
// neither invocation, and the runtime image has no Go toolchain.
//
// It returns NO input when no scanner is configured, so the prompt builders omit
// the security section entirely. Returning a zero-value input instead would claim
// SECURITY_REVIEW is ON and render the "no go.mod" body on a step that never
// opted in — the documented nil-disables contract would never fire.
//
// The funnel's findings are replaced by the validated subset so a finding with a
// drifted rule_id never reaches the model — and its removal is counted, so a
// zero-findings line can distinguish "clean" from "suppressed".
func (s *checkoutExecutionStep) buildSecurityInput(
	ctx context.Context,
	worktreePath string,
	funnel *FunnelResult,
) []prompts.SecurityInput {
	var input prompts.SecurityInput
	if s.citationValidator != nil && funnel.Ran && funnel.FindingsJSON != "" {
		validated, err := s.citationValidator.Validate(ctx, []byte(funnel.FindingsJSON))
		if err != nil {
			glog.Warningf("citation validation skipped: %v", err)
		} else {
			funnel.FindingsJSON = string(validated.Findings)
			input.DroppedCount = validated.DroppedCount
		}
	}
	if s.securityScanner == nil {
		return nil
	}
	result := s.securityScanner.Scan(ctx, worktreePath)
	input.Status = result.Status
	input.Detail = result.Detail
	input.Modules = result.Modules
	encoded, err := json.Marshal(result.Findings)
	if err != nil {
		glog.Warningf("marshal security findings failed: %v", err)
		return nil
	}
	input.FindingsJSON = string(encoded)
	return []prompts.SecurityInput{input}
}

// runReview decides how the review runs. When the added-line counts could not
// be computed the chunk planner has no input, so the review runs once, unscoped,
// with a warning naming the failure. Otherwise the changed-file inventory is
// partitioned: one chunk means the review is below the engage threshold and runs
// once, unscoped (the pre-chunking path, byte-identical); more than one chunk
// means the chunked path.
func (s *checkoutExecutionStep) runReview(
	ctx context.Context,
	md *agentlib.Markdown,
	worktreePath string,
	baseRef string,
	funnel FunnelResult,
	sec []prompts.SecurityInput,
) (*agentlib.Result, error) {
	if funnel.InventoryDetail != "" {
		glog.Warningf("review chunking skipped: %s", funnel.InventoryDetail)
		return s.runUnscopedReview(ctx, md, worktreePath, baseRef, funnel, sec)
	}
	chunks := PartitionReviewChunks(funnel.ChangedFiles, s.chunkConfig)
	if len(chunks) == 1 {
		glog.V(2).
			Infof("review chunk 1/1 files=%d additions=%d", len(chunks[0].Files), chunks[0].Additions)
		return s.runUnscopedReview(ctx, md, worktreePath, baseRef, funnel, sec)
	}
	return s.runChunkedReview(ctx, md, worktreePath, baseRef, funnel, chunks, sec)
}

// runUnscopedReview is the single-run path: one execution prompt covering the
// whole diff, one runner invocation, one verdict. Unchanged from the
// pre-chunking behaviour.
func (s *checkoutExecutionStep) runUnscopedReview(
	ctx context.Context,
	md *agentlib.Markdown,
	worktreePath string,
	baseRef string,
	funnel FunnelResult,
	sec []prompts.SecurityInput,
) (*agentlib.Result, error) {
	instructions, err := prompts.BuildExecutionInstructions(
		ctx,
		s.claudeConfigDir,
		s.reviewMode,
		baseRef,
		funnel.Ran,
		funnel.FindingsJSON,
		funnel.FailDetail,
		s.maxDuration,
		sec...,
	)
	if err != nil {
		return nil, errors.Wrapf(
			ctx,
			err,
			"build execution instructions base_ref=%s mode=%s",
			baseRef,
			s.reviewMode,
		)
	}

	return s.runClaude(ctx, md, worktreePath, instructions, funnel.Ran)
}

// chunkRunResult is one chunk run's outcome, collected by the dispatching
// goroutine. It carries no markdown handle: the collector is the single writer
// of md (## Salvage, ## Review), so no chunk goroutine can race another.
type chunkRunResult struct {
	index         int
	output        string
	elapsed       time.Duration
	budget        time.Duration // this chunk's own soft budget (WaveChunkDeadline)
	budgetExpired bool
	mooted        bool             // the PR-state watch cancelled this chunk's call
	partial       string           // streamed partial of a budget-expired run
	earlyResult   *agentlib.Result // pre-run terminal result (findings filter failure)
	stepErr       error            // prompt-build failure, propagated as the step error
	err           error            // runner error
}

// isCancellation reports whether err is a context cancellation, i.e. the
// error a sibling chunk returns when the shared chunk context is cancelled.
// Such an error is never the step's result; it is reported only when no
// chunk produced a real outcome.
func isCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// firstChunkIndex returns the lowest index whose result matches, or -1 when
// none does. A nil slot — a chunk the dispatcher never started — never matches.
func firstChunkIndex(
	results []*chunkRunResult,
	match func(*chunkRunResult) bool,
) int {
	for i, result := range results {
		if result != nil && match(result) {
			return i
		}
	}
	return -1
}

// chunkRunFailure builds the step result for a chunk runner error.
func chunkRunFailure(err error) *agentlib.Result {
	return &agentlib.Result{
		Status:  agentlib.AgentStatusFailed,
		Message: fmt.Sprintf("execution claude run failed: %v", err),
	}
}

// maxChunkBudgetUse returns the largest fraction of its OWN soft budget any
// chunk consumed, i.e. max(elapsed_i / budget_i).
//
// This is the concerns gate's key under fan-out, and neither alternative is: the
// wall-clock span hides a chunk that burned its whole budget behind a short run
// (9 chunks at N=3 x 4min is a ~12min span against a 20min threshold), while the
// summed chunk durations double-counts concurrency and demotes every fast run.
// A nil slot — a chunk the dispatcher never started — is skipped. A chunk with no
// recorded budget counts as fully consumed, matching budgetFraction's fail-safe
// direction: ChunkDeadline returns the outer deadline when it is already past,
// so a non-positive chunk budget is reachable and must not fail open.
func maxChunkBudgetUse(results []*chunkRunResult) float64 {
	use := 0.0
	for _, result := range results {
		if result == nil {
			continue
		}
		if fraction := budgetFraction(result.elapsed, result.budget); fraction > use {
			use = fraction
		}
	}
	return use
}

// budgetFraction returns how much of budget the elapsed run consumed. An unknown
// (zero or negative) budget counts as fully consumed, so the gate keeps its
// fail-safe direction instead of dividing by zero.
func budgetFraction(elapsed, budget time.Duration) float64 {
	if budget <= 0 {
		return 1.0
	}
	return float64(elapsed) / float64(budget)
}

// budgetElapsed maps a budget-consumption fraction back onto the soft budget, so
// the 0.8 demotion threshold stays in exactly one place
// (DemotesUnverifiedConcerns) and the gate keeps a single duration comparison.
func budgetElapsed(use float64, budget time.Duration) time.Duration {
	return time.Duration(use * float64(budget))
}

// runChunkedReview runs one scoped review per chunk, up to
// s.chunkConfig.Concurrency at a time, starting chunks in chunk order and
// starting the next unstarted chunk whenever a slot frees. Each chunk gets its
// own deadline from WaveChunkDeadline — the outer soft budget less a floor
// reserved for the remaining waves, never an equal share. Chunk outputs are
// collected by chunk index and merged in chunk order into one ## Review body
// carrying exactly one verdict, posted through the unchanged posting path.
//
// The clone, the allowlist check, and the mechanical funnel ran once, before
// this method. The budget use handed to the concerns gate is the largest
// per-chunk fraction of that chunk's own soft budget any chunk consumed — not
// the wall-clock span and not the sum of the chunk durations. A chunk that
// burned its entire budget must fail-close an approve even when the concurrent
// run finished early, and a fast run must not demote on concurrency alone.
// A one-chunk review never reaches here (runReview routes it to
// runUnscopedReview, whose own fraction is elapsed/REVIEW_MAX_DURATION), and at
// concurrency 1 the chunk budget is the per-wave ChunkDeadline rather than the
// outer budget — the fraction is still each chunk's own.
func (s *checkoutExecutionStep) runChunkedReview(
	ctx context.Context,
	md *agentlib.Markdown,
	worktreePath string,
	baseRef string,
	funnel FunnelResult,
	chunks []ReviewChunk,
	sec []prompts.SecurityInput,
) (*agentlib.Result, error) {
	// Cache PR URL BEFORE any md mutations to avoid matching URLs that Claude
	// writes inside the ## Review section body.
	prURLStr := ExtractPRURL(md)

	runner := s.buildRunner(worktreePath)

	taskContent, err := md.Marshal(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "execution marshal task")
	}

	n := len(chunks)
	concurrency := s.chunkConfig.Concurrency
	if concurrency < 1 {
		concurrency = 1
	}
	outerDeadline := s.currentDateTime.Now().Time().Add(s.maxDuration.Duration())
	// Built once, before dispatch, so no chunk goroutine touches the shared
	// markdown: the watch only reads the PR URL and ref. It is immutable after
	// construction, so one value serves every chunk.
	watch := newPRStateWatch(md, s.prState, s.pollInterval, CancelledDuringExecution)

	glog.V(2).Infof("fan-out start concurrency=%d chunks=%d", concurrency, n)

	results, checkResult, causeErr := s.dispatchChunks(
		ctx,
		md,
		runner,
		taskContent,
		baseRef,
		funnel,
		chunks,
		outerDeadline,
		concurrency,
		watch,
		sec,
	)

	// A pre-chunk check's terminal result wins regardless of what the in-flight
	// chunks reported.
	if checkResult != nil {
		return checkResult, nil
	}

	if outcome, done, err := s.chunkOutcome(ctx, md, results, n, causeErr); done {
		return outcome, err
	}

	// A nil slot is a chunk the dispatcher never started (it broke out after the
	// shared context was cancelled).
	outputs := make([]string, n)
	for i := 0; i < n; i++ {
		if results[i] == nil {
			return &agentlib.Result{
				Status:  agentlib.AgentStatusFailed,
				Message: fmt.Sprintf("execution claude run failed: chunk %d never started", i+1),
			}, nil
		}
		outputs[i] = results[i].output
	}

	merged, _ := MergeChunkReviews(outputs)
	md.ReplaceSection(agentlib.Section{Heading: "## Review", Body: merged})

	return s.postAndRoute(
		ctx,
		md,
		prURLStr,
		worktreePath,
		time.Time(s.currentDateTime.Now()),
		funnel.Ran,
		maxChunkBudgetUse(results),
		merged,
	)
}

// chunkOutcome applies the terminal-outcome rules to the collected chunk
// results. The first matching rule wins, scanning by ascending index so the
// outcome is deterministic; done is false when every chunk produced output.
func (s *checkoutExecutionStep) chunkOutcome(
	ctx context.Context,
	md *agentlib.Markdown,
	results []*chunkRunResult,
	n int,
	causeErr error,
) (result *agentlib.Result, done bool, err error) {
	if i := firstChunkIndex(results, func(r *chunkRunResult) bool {
		return r.stepErr != nil
	}); i >= 0 {
		return nil, true, results[i].stepErr
	}
	if i := firstChunkIndex(results, func(r *chunkRunResult) bool {
		return r.earlyResult != nil
	}); i >= 0 {
		return results[i].earlyResult, true, nil
	}
	// A mooted chunk is a deliberate terminal verdict (the PR merged, closed, or
	// moved), so it wins over the budget and failure rules that its own cancel
	// may have provoked in its siblings. Written here, in the collector, because
	// the verdict lands in the shared markdown.
	if i := firstChunkIndex(results, func(r *chunkRunResult) bool {
		return r.mooted
	}); i >= 0 {
		glog.V(2).Infof("execution: chunk %d/%d cancelled mid-run — PR is moot", i+1, n)
		mootResult, mootErr := mootCancelledResult(ctx, md, s.prState, CancelledDuringExecution)
		return mootResult, true, mootErr
	}
	if i := firstChunkIndex(results, func(r *chunkRunResult) bool {
		return r.budgetExpired
	}); i >= 0 {
		writeSalvage(md, fmt.Sprintf("Chunk %d/%d\n\n%s", i+1, n, results[i].partial))
		s.postFailureMarker(
			ctx,
			md,
			ExtractPRURL(md),
			RunOutcomeBudgetExpired,
			"soft_budget_expired:execution",
		)
		return budgetExpiredResult(md, "execution", s.maxDuration, s.currentDateTime), true, nil
	}
	// The genuine failure that triggered the cancel wins over a sibling it
	// killed: siblings are recorded with a wrapped CLI exit error that does not
	// chain the context error, so an index scan would name a casualty.
	if causeErr != nil {
		return chunkRunFailure(causeErr), true, nil
	}
	if i := firstChunkIndex(results, func(r *chunkRunResult) bool {
		return r.err != nil && !isCancellation(r.err)
	}); i >= 0 {
		return chunkRunFailure(results[i].err), true, nil
	}
	if i := firstChunkIndex(results, func(r *chunkRunResult) bool {
		return r.err != nil
	}); i >= 0 {
		return chunkRunFailure(results[i].err), true, nil
	}
	return nil, false, nil
}

// dispatchChunks starts the chunk reviews in chunk order, up to concurrency at
// a time, and waits for every started goroutine before returning. Each chunk
// receives a deadline from WaveChunkDeadline at dispatch time. The shared chunk
// context is cancelled as soon as any chunk reaches a terminal outcome, so no
// further chunk starts; results are collected by chunk index.
func (s *checkoutExecutionStep) dispatchChunks(
	ctx context.Context,
	md *agentlib.Markdown,
	runner claudelib.ClaudeRunner,
	taskContent, baseRef string,
	funnel FunnelResult,
	chunks []ReviewChunk,
	outerDeadline time.Time,
	concurrency int,
	watch *prStateWatch,
	sec []prompts.SecurityInput,
) ([]*chunkRunResult, *agentlib.Result, error) {
	n := len(chunks)
	chunkCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([]*chunkRunResult, n)
	var checkResult *agentlib.Result
	var mu sync.Mutex
	var wg sync.WaitGroup
	var cancelOnce sync.Once
	// causeErr is the first genuine runner failure, recorded BEFORE it cancels
	// its siblings. The real runner wraps the CLI's exit error
	// (agent/claude.ClaudeRunner.Run) and does not chain the context error, so a
	// sibling killed by the cancel looks like an ordinary failure — reporting it
	// would name a casualty instead of the cause.
	var causeErr error
	triggerCancel := func() { cancelOnce.Do(cancel) }

	sem := make(chan struct{}, concurrency)
	for i := 0; i < n; i++ {
		if chunkCtx.Err() != nil {
			break
		}
		now := s.currentDateTime.Now().Time()
		deadline := WaveChunkDeadline(now, outerDeadline, n-i, concurrency)
		chunkDuration := libtime.Duration(deadline.Sub(now))

		// The seam runs on this dispatching goroutine, outside the concurrent
		// region, before the chunk's slot is filled.
		if early := s.checkBeforeChunk(chunkCtx, md); early != nil {
			checkResult = early
			triggerCancel()
			break
		}

		select {
		case sem <- struct{}{}:
		case <-chunkCtx.Done():
		}
		if chunkCtx.Err() != nil {
			break
		}

		wg.Add(1)
		go func(i int, chunkDuration libtime.Duration) {
			defer wg.Done()
			defer func() { <-sem }()
			result := s.runOneChunk(
				chunkCtx,
				runner,
				taskContent,
				baseRef,
				funnel,
				chunks[i],
				i,
				n,
				chunkDuration,
				concurrency,
				watch,
				sec,
			)
			mu.Lock()
			results[i] = &result
			if causeErr == nil && result.err != nil && !isCancellation(result.err) {
				causeErr = result.err
			}
			mu.Unlock()
			if result.stepErr != nil || result.earlyResult != nil ||
				result.budgetExpired || result.mooted ||
				(result.err != nil && !isCancellation(result.err)) {
				triggerCancel()
			}
		}(i, chunkDuration)
	}
	wg.Wait()
	return results, checkResult, causeErr
}

// runOneChunk runs the scoped review for a single chunk. index is the 0-based
// position and count the total chunk count. It writes nothing shared — no
// markdown handle — and returns the chunk's outcome for the collector to merge
// after every chunk goroutine has finished.
func (s *checkoutExecutionStep) runOneChunk(
	ctx context.Context,
	runner claudelib.ClaudeRunner,
	taskContent string,
	baseRef string,
	funnel FunnelResult,
	chunk ReviewChunk,
	index, count int,
	chunkDuration libtime.Duration,
	concurrency int,
	watch *prStateWatch,
	sec []prompts.SecurityInput,
) chunkRunResult {
	glog.V(2).
		Infof("review chunk %d/%d files=%d additions=%d", index+1, count, len(chunk.Files), chunk.Additions)
	chunkFindings, err := FilterFindingsByBasenames(ctx, funnel.FindingsJSON, chunk.Files)
	if err != nil {
		return chunkRunResult{index: index, earlyResult: &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: fmt.Sprintf("execution chunk findings filter failed: %v", err),
		}}
	}
	// The chunk's file paths are PR-author-controlled, so neutralize code fences
	// before they reach the prompt (pkg/prompts cannot do it: it would cycle).
	neutralized := neutralizeChunkFiles(chunk.Files)

	instructions, err := prompts.BuildChunkExecutionInstructions(
		ctx,
		s.claudeConfigDir,
		s.reviewMode,
		baseRef,
		index+1,
		count,
		neutralized,
		chunkFindings,
		chunkDuration,
		concurrency,
		sec...,
	)
	if err != nil {
		return chunkRunResult{index: index, stepErr: errors.Wrapf(
			ctx,
			err,
			"build execution instructions base_ref=%s mode=%s",
			baseRef,
			s.reviewMode,
		)}
	}

	prompt := claudelib.BuildPrompt(instructions.String(), nil, taskContent)
	run := runWatchedWithSoftBudget(
		ctx,
		runner,
		prompt,
		chunkDuration,
		watch,
	)
	glog.V(2).Infof("fan-out chunk %d/%d finished elapsed=%s", index+1, count, run.Elapsed)
	result := chunkRunResult{
		index:   index,
		elapsed: run.Elapsed,
		budget:  chunkDuration.Duration(),
	}
	switch {
	case run.Mooted:
		// The collector records the terminal verdict: a chunk goroutine never
		// writes the shared markdown.
		result.mooted = true
	case run.Err != nil && run.Expired:
		glog.V(2).Infof(
			"execution: chunk %d/%d soft time budget exceeded nextPhase=human_review",
			index+1,
			count,
		)
		result.budgetExpired = true
		result.partial = ExtractBudgetPartial(run.Result, run.Err)
		result.err = run.Err
	case run.Err != nil:
		result.err = run.Err
	default:
		result.output = run.Result.Result
	}
	return result
}

// neutralizeChunkFiles returns the chunk's file paths with code fences
// neutralized, one per input path and in input order.
func neutralizeChunkFiles(files []string) []string {
	neutralized := make([]string, 0, len(files))
	for _, f := range files {
		neutralized = append(neutralized, neutralizeCodeFences(f))
	}
	return neutralized
}

// checkAllowlist returns a non-nil Result if the cloneURL is blocked by the
// allowlist or fails to parse. Returns nil when the clone is permitted.
// Must be called before EnsureWorktree — cloning is the trust boundary.
func (s *checkoutExecutionStep) checkAllowlist(
	ctx context.Context,
	cloneURL string,
) *agentlib.Result {
	if len(s.repoAllowlist) == 0 {
		return nil
	}
	parts, parseErr := git.ParseCloneURLParts(ctx, cloneURL)
	if parseErr != nil {
		return &agentlib.Result{
			Status: agentlib.AgentStatusFailed,
			Message: fmt.Sprintf(
				"execution step: failed to parse clone_url for allowlist check: %v",
				parseErr,
			),
		}
	}
	repoKey := parts.Host + "/" + parts.Owner + "/" + parts.Repo
	if repoallowlist.IsAllowed(s.repoAllowlist, repoKey) {
		return nil
	}
	return &agentlib.Result{
		Status: agentlib.AgentStatusNeedsInput,
		Message: fmt.Sprintf(
			"execution step: repo %q is not on the allowlist (%d entries); task routed to human review without clone",
			repoKey,
			len(s.repoAllowlist),
		),
	}
}

// ExtractPRURL scans md.Preamble plus every section before the first "## "
// (H2) heading for a GitHub PR URL. agentlib splits sections at both "# " (H1)
// and "## " (H2), so when the watcher writes the task body as:
//
//	# PR Review: <title>
//	<PR URL>
//	## Plan
//
// md.Preamble is always empty and the URL sits inside the H1 section body.
// Stopping at the first H2 prevents matching URLs Claude writes inside ## Review.
func ExtractPRURL(md *agentlib.Markdown) string {
	if u := githubPRURLPattern.FindString(md.Preamble); u != "" {
		return u
	}
	for _, sec := range md.Sections {
		if strings.HasPrefix(sec.Heading, "## ") {
			break // stop at first H2 — Claude-authored body starts here
		}
		if u := githubPRURLPattern.FindString(sec.Heading + "\n" + sec.Body); u != "" {
			return u
		}
	}
	return ""
}

// buildRunner returns the injected runner, or builds a fresh ClaudeRunner bound
// to the worktree when none was injected (production). Shared by the unscoped
// and the chunked run paths so they cannot drift on runner configuration.
func (s *checkoutExecutionStep) buildRunner(worktreePath string) claudelib.ClaudeRunner {
	if s.runner != nil {
		return s.runner
	}
	return NewWorktreeRunner(WorktreeRunnerConfig{
		ClaudeConfigDir: s.claudeConfigDir,
		AllowedTools:    s.allowedTools,
		Model:           s.model,
		Env:             s.env,
	}, worktreePath, s.usage)
}

func (s *checkoutExecutionStep) runClaude(
	ctx context.Context,
	md *agentlib.Markdown,
	worktreePath string,
	instructions claudelib.Instructions,
	funnelRan bool,
) (*agentlib.Result, error) {
	// Cache PR URL BEFORE any md mutations to avoid matching URLs that Claude
	// writes inside the ## Review section body.
	prURLStr := ExtractPRURL(md)

	runner := s.buildRunner(worktreePath)

	taskContent, err := md.Marshal(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "execution marshal task")
	}

	prompt := claudelib.BuildPrompt(instructions.String(), nil, taskContent)
	run := runWatchedWithSoftBudget(
		ctx,
		runner,
		prompt,
		s.maxDuration,
		newPRStateWatch(md, s.prState, s.pollInterval, CancelledDuringExecution),
	)
	runResult, runErr, budgetExpired, runElapsed := run.Result, run.Err, run.Expired, run.Elapsed
	if runErr != nil {
		// A cancelled call (PR merged / closed / moved mid-run) writes the
		// terminal verdict BEFORE ## Review — nothing is posted.
		if run.Mooted {
			glog.V(2).Infof("execution: claude run cancelled mid-run — PR is moot")
			return mootCancelledResult(ctx, md, s.prState, CancelledDuringExecution)
		}
		// Budget expiry (a FIRED run-context deadline) routes to human_review
		// BEFORE ## Review is written or the review posted — never retried here.
		// The streamed partial (if any) is salvaged under ## Salvage so the run
		// never dies with a blank task; a salvaged partial is never posted.
		if budgetExpired {
			glog.V(2).
				Infof("execution: soft time budget %s exceeded nextPhase=human_review", s.maxDuration)
			writeSalvage(md, ExtractBudgetPartial(runResult, runErr))
			s.postFailureMarker(
				ctx,
				md,
				prURLStr,
				RunOutcomeBudgetExpired,
				"soft_budget_expired:execution",
			)
			return budgetExpiredResult(md, "execution", s.maxDuration, s.currentDateTime), nil
		}
		return &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: fmt.Sprintf("execution claude run failed: %v", runErr),
		}, nil
	}

	// Vault-first invariant: write ## Review BEFORE any API call.
	reviewBody := reviewBodyFromRun(runResult)
	md.ReplaceSection(agentlib.Section{
		Heading: "## Review",
		Body:    reviewBody,
	})

	return s.postAndRoute(
		ctx,
		md,
		prURLStr,
		worktreePath,
		time.Time(s.currentDateTime.Now()),
		funnelRan,
		budgetFraction(runElapsed, s.maxDuration.Duration()),
		s.reviewRunText(ctx, reviewBody, runResult),
	)
}

// reviewRunText returns the text the verdict must be parsed from.
//
// It is the review body the vault holds, with one exception: when that body
// carries no review at all, the run's own transcript may still hold the review
// the final result left behind — the model emitted it in an earlier assistant
// turn and ended on a closing remark. In that case the recovered text is passed
// on, so resolveReviewBody can recognise a clean review and post its APPROVE
// instead of treating the run as having produced none.
//
// Every other run keeps the body unchanged: a run with no review anywhere has no
// transcript text to recover, and a body that already carries a review is never
// replaced.
func (s *checkoutExecutionStep) reviewRunText(
	ctx context.Context,
	reviewBody string,
	runResult *claudelib.ClaudeResult,
) string {
	if !IsNoReviewReason(ParseVerdict(reviewBody).Reason, reviewBody) {
		return reviewBody
	}
	if runResult == nil || runResult.SessionID == "" {
		return reviewBody
	}
	configDir, err := s.claudeConfigDir.Resolve(ctx)
	if err != nil || configDir == "" {
		return reviewBody
	}
	recovered := transcriptReviewText(configDir, runResult.SessionID)
	if recovered == "" {
		return reviewBody
	}
	glog.V(2).Infof(
		"execution: ## Review carries no review — recovered verdict text from the transcript len=%d",
		len(recovered),
	)
	return recovered
}

// reviewBodyFromRun returns the text to write as the review body. It prefers the
// run's final Result, but falls back to the streamed Partial when the final text
// carries no verdict block.
//
// The model can emit the review — verdict block and all — mid-run and then end on
// a follow-up turn (e.g. reacting to a background test run finishing), so the final
// Result holds only that closing remark. ParseVerdict then fail-closes on it with
// "no verdict block" and the review is skipped rather than posted, which reads
// downstream as a PR that simply got no review. Observed on bborbe/nuke#495
// (2026-10-15): the run produced a complete `approve` review at 14:08 and ended at
// 14:14 on "The background test run completed successfully ... The review stands as
// written above." (116 chars), so nothing was posted.
//
// Falling back here rather than in postAndRoute keeps the vault's ## Review section
// holding the text the verdict was actually parsed from.
func reviewBodyFromRun(result *claudelib.ClaudeResult) string {
	if result == nil {
		return ""
	}
	if _, _, ok := findVerdictBlock(result.Result); ok {
		return result.Result
	}
	if result.Partial != "" {
		if _, _, ok := findVerdictBlock(result.Partial); ok {
			return result.Partial
		}
	}
	return result.Result
}

// demotesUnverifiedConcerns reports whether an approve carrying an unexamined
// concern must fail-close because the work consumed its budget. budgetUse is the
// fraction of a single review's budget consumed — the worst chunk's own fraction
// under fan-out — mapped back onto the soft budget so the 0.8 threshold stays in
// DemotesUnverifiedConcerns alone.
func (s *checkoutExecutionStep) demotesUnverifiedConcerns(
	reviewBody string,
	budgetUse float64,
) bool {
	return DemotesUnverifiedConcerns(
		reviewBody,
		budgetElapsed(budgetUse, s.maxDuration.Duration()),
		s.maxDuration.Duration(),
	)
}

// postAndRoute handles the posting sequence after ## Review has been written to
// the vault. Extracted for testability — tests call this directly without Claude.
// budgetUse is the fraction of a single review's soft budget the work consumed:
// elapsed/budget for the sequential run, and max(elapsed_i / budget_i) across
// chunks for a fan-out. The concerns gate keys its demotion decision on it.
// runText is the text the run itself produced (the model's final output, or the
// merged chunk body) — the authority on what was reviewed, used when the
// ## Review copy carries nothing (see resolveReviewBody).
func (s *checkoutExecutionStep) postAndRoute(
	ctx context.Context,
	md *agentlib.Markdown,
	prURLStr string,
	worktreePath string,
	jobRunTime time.Time,
	funnelRan bool,
	budgetUse float64,
	runText string,
) (*agentlib.Result, error) {
	// nil poster = skip posting (cmd/run-task with --skip-post).
	if s.prPoster == nil {
		return &agentlib.Result{
			Status:    agentlib.AgentStatusDone,
			NextPhase: "ai_review",
		}, nil
	}

	// Extract verdict + summary from ## Review (already written to vault). A
	// blank section whose run produced a clean review is the one case where the
	// run text, not the section, decides the verdict — see resolveReviewBody.
	reviewBody := resolveReviewBody(ctx, md, runText)
	verdict := ParseVerdict(reviewBody)
	// A review whose whole body is the fenced verdict block strips to nothing;
	// ReviewBody falls back to the block's own summary rather than posting the
	// poster's "no summary produced" placeholder, which claims the model wrote
	// no summary when it did.
	summary := ReviewBody(reviewBody)

	verdict, demotionReason := s.demotionReasonFor(verdict, reviewBody, funnelRan, budgetUse)

	// A demoted review must never post a request-changes event whose body says
	// nothing about why. Prepend the reason; the full review prose survives
	// beneath it (the reason is never substituted for the review).
	if demotionReason != "" {
		summary = demotionReason + "\n\n" + summary
	}

	// Diagnostic for the recurring false-CHANGES_REQUESTED symptom: a
	// request-changes verdict produced by ParseVerdict fail-closing (empty /
	// unparseable / no-verdict-block) on a review whose posted body looks like a
	// clean approve. The raw reviewBody the parser saw is lost once this Job's
	// pod is GC'd, so surface the reason + length + tail here — the next
	// recurrence is then self-diagnosing from pod logs alone. Legitimate
	// request-changes verdicts (model-authored reason) do NOT log.
	if verdict.Verdict == VerdictRequestChanges && isFailClosedReason(verdict.Reason) {
		glog.Warningf(
			"pr-reviewer fail-closed to request-changes: reason=%q reviewBody_len=%d reviewBody_tail=%q",
			verdict.Reason,
			len(reviewBody),
			lastChars(reviewBody, 300),
		)
	}

	// No-review gate — see noReviewResult for why this is keyed on
	// IsNoReviewReason and not the wider isFailClosedReason set.
	if skipResult, skip := s.noReviewResult(md, verdict, reviewBody, jobRunTime); skip {
		s.postFailureMarker(ctx, md, prURLStr, RunOutcomeNoReview, "no_review_produced")
		return skipResult, nil
	}

	prInfo, earlyResult := s.resolvePRInfo(ctx, md, prURLStr, jobRunTime)
	if earlyResult != nil {
		return earlyResult, nil
	}

	// Get head SHA from frontmatter.
	ref, _ := md.Frontmatter.String("ref")

	// Post the review.
	result := s.prPoster.Post(ctx, PostRequest{
		PR:      *prInfo,
		HeadSHA: ref,
		Verdict: verdict.Verdict,
		Summary: summary,
		WorkDir: worktreePath,
	})

	// Always append diagnostic block — one entry per Job run, append-only.
	appendDiagnosticsSection(
		md,
		buildDiagnosticBlock(jobRunTime, md.Frontmatter.TriggerCount(), result),
	)

	// Route based on outcome.
	if result.Outcome == "success" || result.Class == ErrorClassNotAFailure {
		return &agentlib.Result{
			Status:    agentlib.AgentStatusDone,
			NextPhase: "ai_review",
		}, nil
	}

	// A failed post is not a hand-off. The routing stays Done + human_review —
	// a blocked PR does need a human — but without this stamp the record is
	// indistinguishable from a review awaiting the operator.
	stampRunOutcome(md, RunOutcomePostFailed, postFailureReason(result))
	s.postFailureMarker(ctx, md, prURLStr, RunOutcomePostFailed, postFailureReason(result))
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: "human_review",
		Message:   "posting failed: " + result.ErrorMessage,
	}, nil
}

// demotionReasonFor applies the three fail-closed gates in precedence order —
// funnel, then concerns, then blocking — and reports which one (if any)
// converted an approve to request-changes, plus the chunked-fold reason when the
// fold already produced the verdict. Every gate keeps its condition, comment,
// and precedence exactly as it was inline in postAndRoute; this helper exists
// only to keep postAndRoute within the funlen/gocognit budgets.
func (s *checkoutExecutionStep) demotionReasonFor(
	verdict Result,
	reviewBody string,
	funnelRan bool,
	budgetUse float64,
) (Result, string) {
	var demotionReason string

	// Fail-closed gate: the Go-side mechanical funnel could not run, so the model
	// had NO machine-verified MUST-tier result. An `approve` here is unverified —
	// override it to request-changes in code rather than trust the model to have
	// self-gated per the funnel-failed prompt (self-gating on a weak model is the
	// exact silent-approve this agent's Go-side funnel exists to prevent). Mirrors
	// the unparseable-verdict fail-close below; request-changes verdicts already
	// produced by the model are left untouched.
	if !funnelRan && verdict.Verdict == VerdictApprove {
		verdict = Result{Verdict: VerdictRequestChanges, Reason: ReasonFunnelDidNotRun}
		demotionReason = ReasonFunnelDidNotRun
	}
	// Fail-closed gate: the review flags one or more ## Plan concerns as
	// unexamined admissions yet still emits approve. Budget-keyed (spec 004's
	// named follow-up lever): only a run that consumed at least 0.8 of its soft
	// budget fail-closes — a budget-heavy run that stopped before examining its
	// concerns must never green-light a PR, while a `not-verified` on a run that
	// finished well inside the budget is provably a mislabel (the model had
	// budget left and examined the concern) and the approve stands. Under fan-out
	// the budget is the chunk's own, and the worst chunk decides (budgetUse =
	// max(elapsed_i / budget_i)) — the wall span would hide a chunk that burned
	// its whole budget behind a short concurrent run. The disposition is the
	// admission; concern prose is never inspected. Fires only when the funnel
	// gate above did not already demote the verdict (i.e. the funnel ran) — an
	// unverified concern is the more specific diagnosis and keeps its reason.
	if verdict.Verdict == VerdictApprove && s.demotesUnverifiedConcerns(reviewBody, budgetUse) {
		verdict = Result{Verdict: VerdictRequestChanges, Reason: ReasonConcernsNotVerified}
		demotionReason = ReasonConcernsNotVerified
	}

	// Fail-closed gate: the model emitted `approve` while a comment carries
	// `blocking: true` (or the severity fallback says a comment blocks) — the
	// model contradicted itself. Override to request-changes so an approve never
	// posts while a blocking finding exists. Composed AFTER the funnel and
	// concerns gates: each gate only overrides approve → request-changes, so the
	// earlier, coarser gates keep their reasons (funnel first, then concerns,
	// then blocking) and this gate never rewrites an already-fail-closed verdict.
	preBlockingVerdict := verdict.Verdict
	verdict = ApplyBlockingGate(verdict, reviewBody)
	if preBlockingVerdict == VerdictApprove && verdict.Verdict == VerdictRequestChanges {
		demotionReason = ReasonBlockingFindingPresent
	}

	// The chunked fold sets the merged verdict to request-changes with
	// chunkReviewChangesReason before postAndRoute parses the merged body, so the
	// same body must gain the same first line. The empty guard keeps the funnel /
	// concerns / blocking reason when one of those gates already fired.
	if demotionReason == "" && verdict.Verdict == VerdictRequestChanges &&
		verdict.Reason == chunkReviewChangesReason {
		demotionReason = chunkReviewChangesReason
	}

	return verdict, demotionReason
}

// noReviewResult reports whether the run produced no review at all and, when it
// did, returns the terminal result for it: no verdict review is posted, an
// `outcome: skipped` diagnostic block is appended, and the task routes to
// human_review.
//
// The qualifying case is a run that produced no review at all — an empty body, or
// a body with no review content (no markdown heading), which is the shape a
// tool-error marker such as `(tool 'WebFetch' unavailable)` has. Posting such a
// run's fail-closed request-changes publishes a blocking review the model never
// wrote: indistinguishable from a real change request, and it blocks the merge
// exactly like one. Observed 2026-10-11 on bborbe/nuke#446, where a run whose
// result was that marker posted a review with that body and GitHub state
// CHANGES_REQUESTED, holding the PR from merge.
//
// Note the deliberate narrowness: `no verdict block` alone is NOT the signal.
// ParseVerdict returns it just as readily for a real review whose model omitted
// the JSON block (e.g. a body whose only content is a `### Must Fix` section).
// That review DID happen and must keep posting — suppressing it would hide real
// blocking findings, a worse failure than the one this gate fixes. IsNoReviewReason
// therefore consults the body.
//
// Deliberately keyed on IsNoReviewReason, NOT the wider isFailClosedReason set:
// its other five reasons (funnel did not run, concerns not verified, blocking
// finding present, malformed JSON, unknown verdict) demote a review the model DID
// write and must keep posting. Keying on the wider set would silently stop the
// agent publishing its real blocking reviews.
//
// The skip posts no verdict review, but it does post a best-effort failure-marker
// COMMENT naming the run (see postFailureMarker). The marker carries no verdict and
// never changes the routing; mapVerdictAndSummary is untouched (spec 060). The skip
// stays visible in ## Diagnostics and in the run_outcome stamp, and the
// human_review routing keeps a no-review run visible to the operator.
//
// The one case that never reaches this gate is a CLEAN review: reviewRunText
// recovers the review from the session transcript when the ## Review copy carries
// nothing, and resolveReviewBody adopts it once it proves the run reviewed and
// found nothing (see IsCleanReview). So an empty body here means the run produced
// no review evidence at all — not that it approved silently.
// A method rather than a package function, matching its sibling guard
// resolvePRInfo directly below — both are "decide something about this run, or
// return an early result from postAndRoute".
func (s *checkoutExecutionStep) noReviewResult(
	md *agentlib.Markdown,
	verdict Result,
	reviewBody string,
	jobRunTime time.Time,
) (*agentlib.Result, bool) {
	if !IsNoReviewReason(verdict.Reason, reviewBody) {
		return nil, false
	}
	glog.Warningf(
		"pr-reviewer skipping post: run produced no review (reason=%q reviewBody_len=%d reviewBody_tail=%q)",
		verdict.Reason,
		len(reviewBody),
		lastChars(reviewBody, 300),
	)
	appendDiagnosticsSection(
		md,
		buildDiagnosticBlock(jobRunTime, md.Frontmatter.TriggerCount(), PostResult{
			Outcome:     "skipped",
			FailureStep: "no_review_produced",
			ErrorMessage: fmt.Sprintf(
				"run produced no review (%s) — nothing posted, so no false blocking review can block the merge",
				verdict.Reason,
			),
		}),
	)
	// A deliberate no-post is not a completed review either: same phase, same
	// empty current_job, so it needs the same machine-readable marker.
	stampRunOutcome(md, RunOutcomeNoReview, "no_review_produced")
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: "human_review",
		Message:   "no review produced — post skipped",
	}, true
}

// resolveReviewBody returns the text the verdict must be parsed from.
//
// The ## Review section is normally the run's output verbatim, so the two agree.
// They disagree when the run's final result is a closing remark — the model
// emitted the review, verdict block included, in an earlier turn and then ended
// on a note about a background test or "the review is complete". runClaude
// recovers that earlier text from the session transcript (see reviewRunText), so
// runText here can carry the review while the section carries only the remark.
// In that case the run DID review and found nothing, and treating it as "no
// review produced" leaves the PR at REVIEW_REQUIRED forever with no review on it
// at all. The recovered text is adopted and written back into ## Review, so the
// vault holds the text the verdict was parsed from.
//
// Every other disagreement keeps the section unchanged: a run that produced no
// review evidence still routes to the skip, and a section that already carries a
// review is never overridden.
func resolveReviewBody(
	ctx context.Context,
	md *agentlib.Markdown,
	runText string,
) string {
	var body string
	if sec, ok := md.FindSection("## Review"); ok && sec != nil {
		body = sec.Body
	}
	if !IsNoReviewReason(ParseVerdict(body).Reason, body) {
		return body
	}
	if !IsCleanReview(runText, planConcernCount(ctx, md)) {
		return body
	}
	glog.V(2).Infof(
		"execution: ## Review carries no review but the run is a clean review — using the run text len=%d",
		len(runText),
	)
	md.ReplaceSection(agentlib.Section{Heading: "## Review", Body: runText})
	return runText
}

// planConcernCount returns how many concerns the ## Plan section named, or 0
// when there is no plan or it cannot be parsed. A plan that cannot be read
// imposes no coverage requirement: the clean-review predicate then rests on the
// verdict block alone rather than on a concern count invented from nothing.
func planConcernCount(ctx context.Context, md *agentlib.Markdown) int {
	sec, ok := md.FindSection("## Plan")
	if !ok || sec == nil {
		return 0
	}
	concerns, err := parsePlanningConcerns(ctx, sec.Body)
	if err != nil {
		return 0
	}
	return len(concerns)
}

// postFailureMarker posts a best-effort COMMENT naming a run that ended without
// posting a verdict. Delegates to the package-level postFailureMarker so the
// planning and review phases post the same marker.
func (s *checkoutExecutionStep) postFailureMarker(
	ctx context.Context,
	md *agentlib.Markdown,
	prURLStr, outcome, reason string,
) {
	postFailureMarker(ctx, s.prPoster, md, prURLStr, outcome, reason)
}

// resolvePRInfo validates and parses the PR URL, writes diagnostics on failure,
// and returns either a parsed PRInfo or an early result to return from postAndRoute.
func (s *checkoutExecutionStep) resolvePRInfo(
	ctx context.Context,
	md *agentlib.Markdown,
	prURLStr string,
	jobRunTime time.Time,
) (*prurl.PRInfo, *agentlib.Result) {
	tc := md.Frontmatter.TriggerCount()
	if prURLStr == "" {
		appendDiagnosticsSection(md, buildDiagnosticBlock(jobRunTime, tc, PostResult{
			Outcome:      "failed",
			FailureStep:  "pr_url_extraction",
			Class:        ErrorClassPermanent,
			ErrorMessage: "no GitHub PR URL found in task preamble",
		}))
		return nil, &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: "posting skipped: no GitHub PR URL found in task preamble",
		}
	}

	prInfo, parseErr := prurl.ParsePRURL(ctx, prURLStr)
	if parseErr != nil {
		appendDiagnosticsSection(md, buildDiagnosticBlock(jobRunTime, tc, PostResult{
			Outcome:      "failed",
			FailureStep:  "pr_url_parse",
			Class:        ErrorClassPermanent,
			ErrorMessage: fmt.Sprintf("failed to parse PR URL %q: %v", prURLStr, parseErr),
		}))
		return nil, &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: fmt.Sprintf("posting skipped: failed to parse PR URL: %v", parseErr),
		}
	}

	if prInfo.Platform != prurl.PlatformGitHub {
		glog.Warningf(
			"posting skipped: non-GitHub platform %q for URL %q",
			prInfo.Platform,
			prURLStr,
		)
		appendDiagnosticsSection(md, buildDiagnosticBlock(jobRunTime, tc, PostResult{
			Outcome:     "failed",
			FailureStep: "pr_url_platform",
			Class:       ErrorClassPermanent,
			ErrorMessage: fmt.Sprintf(
				"non-GitHub platform %q is out of scope for posting",
				prInfo.Platform,
			),
		}))
		return nil, &agentlib.Result{
			Status:    agentlib.AgentStatusDone,
			NextPhase: "ai_review",
		}
	}

	return prInfo, nil
}

// appendDiagnosticsSection appends block to the ## Diagnostics section (creates
// it if absent). Append-only — one block per Job run preserves history.
func appendDiagnosticsSection(md *agentlib.Markdown, block string) {
	var existingBody string
	if existing, ok := md.FindSection("## Diagnostics"); ok && existing != nil {
		existingBody = existing.Body
	}
	newBody := strings.TrimLeft(existingBody+"\n"+block, "\n")
	md.ReplaceSection(agentlib.Section{Heading: "## Diagnostics", Body: newBody})
}

// buildDiagnosticBlock formats one posting-attempt entry for ## Diagnostics.
// Success emits a compact one-liner; failure emits a fenced YAML block.
func buildDiagnosticBlock(jobRunTime time.Time, triggerCount int, result PostResult) string {
	if result.Outcome == "success" {
		return fmt.Sprintf("job_run: %s outcome: success review_id: %d\n",
			jobRunTime.UTC().Format(time.RFC3339), result.ReviewID)
	}
	// A deliberate no-post (the run produced no review) is not a failure and must
	// not be reported as one — the reader of ## Diagnostics would otherwise see
	// `outcome: failed` for a run that behaved correctly.
	if result.Outcome == "skipped" {
		return fmt.Sprintf(
			"```yaml\njob_run: %s\ntrigger_count: %d\noutcome: skipped\nfailure_step: %s\nerror_message: %q\n```\n",
			jobRunTime.UTC().Format(time.RFC3339),
			triggerCount,
			result.FailureStep,
			result.ErrorMessage,
		)
	}
	httpStatusStr := "null"
	if result.HTTPStatus != 0 {
		httpStatusStr = fmt.Sprintf("%d", result.HTTPStatus)
	}
	respBody := result.ResponseBody
	if respBody == "" {
		respBody = "<empty>"
	}
	block := fmt.Sprintf(
		"```yaml\njob_run: %s\ntrigger_count: %d\noutcome: failed\nfailure_step: %s\nclass: %s\nescalate_hint: %v\nattempt: %d\nhttp_status: %s\nerror_message: %q\nresponse_body: %q\nelapsed_ms: %d\n",
		jobRunTime.UTC().Format(time.RFC3339),
		triggerCount,
		result.FailureStep,
		result.Class,
		result.EscalateHint,
		result.Attempt,
		httpStatusStr,
		result.ErrorMessage,
		respBody,
		result.ElapsedMs,
	)
	// Rate-limit headers are emitted only when present so an ordinary failure
	// produces a byte-identical block to the pre-rate-limit format.
	if result.RateLimitRemaining != "" {
		block += fmt.Sprintf("rate_limit_remaining: %s\n", result.RateLimitRemaining)
	}
	if result.RateLimitReset != "" {
		block += fmt.Sprintf("rate_limit_reset: %s\n", result.RateLimitReset)
	}
	return block + "```\n"
}

// extractRequiredFrontmatter pulls the four required frontmatter fields for
// the execution phase and returns a Failed result when any is missing. The
// caller short-circuits with the result; nil means all fields are present.
func extractRequiredFrontmatter(
	md *agentlib.Markdown,
) (cloneURL, ref, taskID, baseRef string, missing *agentlib.Result) {
	cloneURL, _ = md.Frontmatter.String("clone_url")
	ref, _ = md.Frontmatter.String("ref")
	taskID, _ = md.Frontmatter.String("task_identifier")
	baseRef, _ = md.Frontmatter.String("base_ref")
	switch {
	case cloneURL == "":
		missing = &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: "execution step: clone_url is missing from task frontmatter",
		}
	case ref == "":
		missing = &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: "execution step: ref is missing from task frontmatter",
		}
	case baseRef == "":
		missing = &agentlib.Result{
			Status:  agentlib.AgentStatusFailed,
			Message: "execution step: base_ref is missing from task frontmatter",
		}
	}
	return cloneURL, ref, taskID, baseRef, missing
}
