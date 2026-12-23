// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
	libtime "github.com/bborbe/time"
)

// ShouldVerifyPostForTest exposes reviewStep.shouldVerifyPost for unit testing
// without exposing it to production callers.
func ShouldVerifyPostForTest(ctx context.Context, md *agentlib.Markdown) (bool, error) {
	s := &reviewStep{}
	return s.shouldVerifyPost(ctx, md)
}

// BuildDiagnosticBlockForTest exposes buildDiagnosticBlock for unit testing.
func BuildDiagnosticBlockForTest(
	jobRunTime time.Time,
	triggerCount int,
	result PostResult,
) string {
	return buildDiagnosticBlock(jobRunTime, triggerCount, result)
}

// BudgetExpiredResultForTest exposes budgetExpiredResult so soft_budget_test.go
// (in the pkg_test package) can assert that the ## Diagnostics stamp comes from
// the injected clock rather than the wall clock.
func BudgetExpiredResultForTest(
	md *agentlib.Markdown,
	stepName string,
	maxDuration libtime.Duration,
	currentDateTime libtime.CurrentDateTimeGetter,
) *agentlib.Result {
	return budgetExpiredResult(md, stepName, maxDuration, currentDateTime)
}

// VerdictPayloadForTest re-exports the unexported verdictPayload so
// review_test.go (in the pkg_test package) can assert on the parsed
// values without exposing the type to production callers.
type VerdictPayloadForTest = verdictPayload

// ExtractVerdictForTest re-exports the unexported extractVerdict so
// review_test.go (in the pkg_test package) can table-test parsing
// across the various LLM response shapes Claude produces.
func ExtractVerdictForTest(raw string) (VerdictPayloadForTest, error) {
	return extractVerdict(context.Background(), raw)
}

// NewGHTokenCheckStepWithURLForTest constructs a ghTokenCheckStep
// pointed at a custom URL (httptest.Server in tests). Production code
// should use NewGHTokenCheckStep which hardcodes the GitHub URL.
func NewGHTokenCheckStepWithURLForTest(token, url string) *ghTokenCheckStep {
	return newGHTokenCheckStep(token, url, githubapimetrics.Noop())
}

// NewGHTokenCheckStepWithURLAndMetricsForTest constructs a ghTokenCheckStep
// against a custom URL with the given counters, so the transport test can
// assert the preflight's /rate_limit request is counted.
func NewGHTokenCheckStepWithURLAndMetricsForTest(
	token, url string,
	apiMetrics githubapimetrics.Metrics,
) *ghTokenCheckStep {
	return newGHTokenCheckStep(token, url, apiMetrics)
}

// ReviewRunTextForTest exposes checkoutExecutionStep.reviewRunText so the
// transcript recovery can be driven without a live claude run.
func ReviewRunTextForTest(
	ctx context.Context,
	configDir claudelib.ClaudeConfigDir,
	reviewBody string,
	runResult *claudelib.ClaudeResult,
) string {
	s := &checkoutExecutionStep{claudeConfigDir: configDir}
	return s.reviewRunText(ctx, reviewBody, runResult)
}

// TranscriptReviewTextForTest exposes transcriptReviewText for unit testing.
func TranscriptReviewTextForTest(configDir, sessionID string) string {
	return transcriptReviewText(configDir, sessionID)
}

// PostAndRouteForTest calls postAndRoute on a minimal checkoutExecutionStep,
// bypassing the Claude runner entirely. The md should already have ## Review
// populated by the test. This allows unit-testing the posting path without
// a live Claude process. The step has no configured budget, so the concerns
// gate fail-closes on any unverified admission regardless of elapsed — that is
// what its existing rows assert.
//
// It models the ordinary path, where the run text and the ## Review body are the
// same value; the run text is passed empty, so the section decides the verdict.
func PostAndRouteForTest(
	ctx context.Context,
	prPoster PrPoster,
	md *agentlib.Markdown,
	prURLStr string,
	worktreePath string,
	jobRunTime time.Time,
	funnelRan bool,
) (*agentlib.Result, error) {
	return PostAndRouteWithRunTextForTest(
		ctx,
		prPoster,
		md,
		prURLStr,
		worktreePath,
		jobRunTime,
		funnelRan,
		"",
	)
}

// PostAndRouteWithRunTextForTest calls postAndRoute with an explicit run text —
// the text the run itself produced, which may differ from the ## Review body
// when that body carries nothing. It exists so the clean-review rescue
// (resolveReviewBody) can be driven without a live claude run.
func PostAndRouteWithRunTextForTest(
	ctx context.Context,
	prPoster PrPoster,
	md *agentlib.Markdown,
	prURLStr string,
	worktreePath string,
	jobRunTime time.Time,
	funnelRan bool,
	runText string,
) (*agentlib.Result, error) {
	s := &checkoutExecutionStep{prPoster: prPoster}
	// budgetUse 1.0 keeps the gate's fail-safe direction: this helper knows no
	// budget, so the run counts as fully consumed and an unverified concern
	// demotes.
	return s.postAndRoute(
		ctx,
		md,
		prURLStr,
		worktreePath,
		jobRunTime,
		funnelRan,
		1.0,
		runText,
	)
}

// PostAndRouteWithBudgetForTest calls postAndRoute on a checkoutExecutionStep
// configured with a soft budget and an explicit run elapsed, bypassing the
// Claude runner entirely. This lets the posting tests drive the budget-keyed
// unverified-concerns gate (DemotesUnverifiedConcerns) with the real demotion
// site: budget is the step's maxDuration and runElapsed is turned into the
// fraction of it the run consumed. A zero budget keeps the gate's fail-safe
// direction — an unknown budget counts as fully consumed.
func PostAndRouteWithBudgetForTest(
	ctx context.Context,
	prPoster PrPoster,
	md *agentlib.Markdown,
	prURLStr string,
	worktreePath string,
	jobRunTime time.Time,
	funnelRan bool,
	budget libtime.Duration,
	runElapsed time.Duration,
) (*agentlib.Result, error) {
	s := &checkoutExecutionStep{prPoster: prPoster, maxDuration: budget}
	return s.postAndRoute(
		ctx,
		md,
		prURLStr,
		worktreePath,
		jobRunTime,
		funnelRan,
		budgetFraction(runElapsed, budget.Duration()),
		"",
	)
}

// ChunkBudgetUseForTest is one synthetic chunk's (elapsed, budget) pair for
// MaxChunkBudgetUseForTest; Nil models a slot the dispatcher never started.
type ChunkBudgetUseForTest struct {
	Elapsed time.Duration
	Budget  time.Duration
	Nil     bool
}

// MaxChunkBudgetUseForTest exposes maxChunkBudgetUse — the concerns gate's key
// under fan-out — so the per-chunk ratio can be asserted without driving real
// elapsed times through a concurrent run.
func MaxChunkBudgetUseForTest(chunks []ChunkBudgetUseForTest) float64 {
	results := make([]*chunkRunResult, len(chunks))
	for i, chunk := range chunks {
		if chunk.Nil {
			continue
		}
		results[i] = &chunkRunResult{elapsed: chunk.Elapsed, budget: chunk.Budget}
	}
	return maxChunkBudgetUse(results)
}

// ParsePlanningConcernsForTest exposes parsePlanningConcerns for unit testing.
func ParsePlanningConcernsForTest(body string) ([]struct{}, error) {
	return parsePlanningConcerns(context.Background(), body)
}

// AppendVerifyDiagnosticForTest exposes appendVerifyDiagnostic for unit testing.
func AppendVerifyDiagnosticForTest(
	ctx context.Context,
	md *agentlib.Markdown,
	result VerifyResult,
) {
	appendVerifyDiagnostic(ctx, md, result)
}

// NormalizeURLForTest exposes normalizeURL for unit testing.
func NormalizeURLForTest(url string) string {
	return normalizeURL(url)
}

// IsFailClosedReasonForTest exposes isFailClosedReason for unit testing.
func IsFailClosedReasonForTest(reason string) bool {
	return isFailClosedReason(reason)
}

// LastCharsForTest exposes lastChars for unit testing.
func LastCharsForTest(s string, n int) string {
	return lastChars(s, n)
}

// AppendDismissDiagnosticForTest exposes appendDismissDiagnostic to the
// _test package.
func AppendDismissDiagnosticForTest(md *agentlib.Markdown, result PostResult) {
	appendDismissDiagnostic(md, result)
}

// AdvanceIfAlreadyReviewedForTest exposes advanceIfAlreadyReviewed for unit
// testing (the ## Review-present idempotency guard).
func AdvanceIfAlreadyReviewedForTest(md *agentlib.Markdown) *agentlib.Result {
	s := &checkoutExecutionStep{}
	return s.advanceIfAlreadyReviewed(md)
}

// PRStateCheckForTest exposes prStateCheck for unit testing the
// merged/closed/open-at-head/open-past-head routing + idempotency without
// exposing it to production callers.
func PRStateCheckForTest(
	ctx context.Context,
	md *agentlib.Markdown,
	client PRStateClient,
) (*agentlib.Result, error) {
	return prStateCheck(ctx, md, client)
}

// PRStateCheckCancelledForTest exposes prStateCheckCancelled so the
// mid-run-cancellation row can drive the superseded-notice trigger.
func PRStateCheckCancelledForTest(
	ctx context.Context,
	md *agentlib.Markdown,
	client PRStateClient,
	cancelledDuring string,
) (*agentlib.Result, error) {
	return prStateCheckCancelled(ctx, md, client, cancelledDuring)
}

// PRStateCheckFromSweepForTest exposes the moot-sweep entry so the
// no-pod-ever-existed row can assert the notice stays quiet there.
func PRStateCheckFromSweepForTest(
	ctx context.Context,
	md *agentlib.Markdown,
	client PRStateClient,
) (*agentlib.Result, error) {
	return prStateCheckFromSweep(ctx, md, client)
}

// LineRangeForTest re-exports the unexported lineRange so funnel_test.go (in
// the pkg_test package) can assert parsed hunk ranges.
type LineRangeForTest = lineRange

// ParseHunkHeaderForTest exposes parseHunkHeader for unit testing.
func ParseHunkHeaderForTest(ctx context.Context, line string) (LineRangeForTest, error) {
	return parseHunkHeader(ctx, line)
}

// ParseHunksForTest exposes parseHunks for unit testing.
func ParseHunksForTest(
	ctx context.Context,
	diffOutput string,
) (map[string][]LineRangeForTest, error) {
	return parseHunks(ctx, diffOutput)
}

// FilterFindingsForTest exposes filterFindings for unit testing.
func FilterFindingsForTest(
	ctx context.Context,
	findingsJSON string,
	changedFiles []string,
	ranges map[string][]LineRangeForTest,
) (string, error) {
	return filterFindings(ctx, findingsJSON, changedFiles, ranges)
}

// ReviewBodyFromRunForTest exposes reviewBodyFromRun so review_body_test.go (in
// the pkg_test package) can assert the Result/Partial fallback without a live
// claude run.
func ReviewBodyFromRunForTest(result *claudelib.ClaudeResult) string {
	return reviewBodyFromRun(result)
}

// SetCheckBeforeChunkForTest installs fn as the step's pre-chunk check so the
// dispatcher's call count, ordering, and abort behaviour are testable without
// exposing the field to production callers.
func SetCheckBeforeChunkForTest(
	step agentlib.Step,
	fn func(ctx context.Context, md *agentlib.Markdown) *agentlib.Result,
) {
	if s, ok := step.(*checkoutExecutionStep); ok {
		s.checkBeforeChunkFn = fn
	}
}
