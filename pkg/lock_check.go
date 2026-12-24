// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/golang/glog"

	prurl "github.com/bborbe/maintainer/prurl"
)

const (
	// lockCheckInitiator is the gateway initiator header value. The misspelling
	// "Initator" is load-bearing: vault-api expects it exactly.
	lockCheckInitiator = "github-pr-review-agent"
	// lockCheckMargin is the holder-side skew margin S: the lock must be valid
	// for more than two minutes past the agent's own clock to pass.
	lockCheckMargin = 120 * time.Second
	// lockCheckDefaultTimeout bounds one check request when cfg.Timeout is unset.
	lockCheckDefaultTimeout = 15 * time.Second
	// lockCheckRetryWindow is the longest time after the first failed check at
	// which a retry attempt may still start.
	lockCheckRetryWindow = 600 * time.Second
)

// LockCheckConfig is the check environment the executor writes on the Job.
type LockCheckConfig struct {
	URL     string
	LockID  string
	Secret  string
	TaskID  string // logged as task=<id>; empty is allowed (PostRequest carries no task id)
	Timeout libtime.Duration
	Now     libtime.CurrentDateTimeGetter
	// Wait blocks for d or until ctx is done. Production passes a context-aware
	// timer; tests inject a fake that advances the clock and records d.
	Wait func(ctx context.Context, d time.Duration) error
	// JobDeadline returns the run's start + MaxReviewDuration. Each attempt is also
	// bounded by the Post call's ctx.Deadline() when that is earlier.
	JobDeadline func() time.Time
}

// enabled reports whether any of the three check variables is set. With none set
// the check is disabled and NewLockCheckingPoster returns the wrapped poster
// unchanged.
func (c LockCheckConfig) enabled() bool {
	return c.URL != "" || c.LockID != "" || c.Secret != ""
}

// complete reports whether all three check variables are set. With any one set
// but another missing the check fails closed as lock_check_config.
func (c LockCheckConfig) complete() bool {
	return c.URL != "" && c.LockID != "" && c.Secret != ""
}

// NewLockCheckingPoster wraps next with the task-file lock check. With none of
// URL, LockID and Secret set it returns next unchanged (today's behaviour); with
// any one set it fails closed when another is missing.
func NewLockCheckingPoster(next PrPoster, cfg LockCheckConfig) PrPoster {
	if !cfg.enabled() {
		return next
	}
	if cfg.Timeout.Duration() <= 0 {
		cfg.Timeout = libtime.Duration(lockCheckDefaultTimeout)
	}
	if cfg.Wait == nil {
		cfg.Wait = waitForLockCheckRetry
	}
	return &lockCheckingPoster{
		next:       next,
		cfg:        cfg,
		httpClient: &http.Client{},
	}
}

// lockCheckResponse is the subset of the vault-api lock response the check
// reads. Other fields (head_sha, phase, ...) are ignored.
type lockCheckResponse struct {
	LockID         string `json:"lock_id"`
	LockValidUntil string `json:"lock_valid_until"`
}

type lockCheckOutcome int

const (
	lockCheckOutcomePass lockCheckOutcome = iota
	lockCheckOutcomeClearFailure
	lockCheckOutcomeError
)

type lockCheckAttempt struct {
	outcome    lockCheckOutcome
	reason     string
	validUntil time.Time
}

// lockCheckingPoster gates every PrPoster method behind the task-file lock
// check. The retry window and last known lock validity are shared across calls
// so a PostFailureMarker call after an exhausted Post does not start a fresh
// ten-minute retry window.
type lockCheckingPoster struct {
	next       PrPoster
	cfg        LockCheckConfig
	httpClient *http.Client

	mu                      sync.Mutex
	firstFailedAt           time.Time
	failedAttempts          int
	lastKnownLockValidUntil time.Time
}

// gate runs the lock check and returns "" when the post may proceed, or the
// failure reason token otherwise.
func (p *lockCheckingPoster) gate(ctx context.Context) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.cfg.complete() {
		p.logFailed("lock_check_config")
		return "lock_check_config"
	}
	timeout := p.cfg.Timeout.Duration()
	for {
		if ctx.Err() != nil {
			p.logFailed("lock_check_error")
			return "lock_check_error"
		}
		now := p.cfg.Now.Now().Time()
		if p.retryWindowExpired(now) {
			p.logFailed("lock_check_error")
			return "lock_check_error"
		}
		attempt := p.checkOnce(ctx, timeout)
		if attempt.outcome != lockCheckOutcomeError {
			return p.handleAnswer(attempt)
		}
		now = p.cfg.Now.Now().Time()
		delay, ok := p.nextRetryDelay(ctx, now, timeout)
		if !ok {
			p.logFailed("lock_check_error")
			return "lock_check_error"
		}
		if err := p.cfg.Wait(ctx, delay); err != nil {
			p.logFailed("lock_check_error")
			return "lock_check_error"
		}
	}
}

// handleAnswer applies a clear answer: a pass resets the retry state and
// records the last known validity; a failure resets it and reports the loss.
func (p *lockCheckingPoster) handleAnswer(attempt lockCheckAttempt) string {
	if attempt.outcome == lockCheckOutcomePass {
		p.firstFailedAt = time.Time{}
		p.failedAttempts = 0
		p.lastKnownLockValidUntil = attempt.validUntil
		glog.Infof("lock-check: ok task=%s", p.cfg.TaskID)
		return ""
	}
	p.firstFailedAt = time.Time{}
	p.failedAttempts = 0
	glog.Warningf("lock-check: lost task=%s reason=%s", p.cfg.TaskID, attempt.reason)
	return attempt.reason
}

func (p *lockCheckingPoster) retryWindowExpired(now time.Time) bool {
	return !p.firstFailedAt.IsZero() && now.Sub(p.firstFailedAt) > lockCheckRetryWindow
}

// nextRetryDelay advances the retry state and returns the wait before the next
// attempt, or false when the window, lock validity, job deadline or context
// deadline leaves no room for it.
func (p *lockCheckingPoster) nextRetryDelay(
	ctx context.Context,
	now time.Time,
	timeout time.Duration,
) (time.Duration, bool) {
	if p.firstFailedAt.IsZero() {
		p.firstFailedAt = now
		p.failedAttempts = 0
	}
	p.failedAttempts++
	delay := lockCheckRetryDelay(p.failedAttempts - 1)
	nextStart := now.Add(delay)
	if nextStart.Sub(p.firstFailedAt) > lockCheckRetryWindow {
		return 0, false
	}
	if p.validityBlocksRetry(nextStart, timeout) {
		return 0, false
	}
	if p.deadlineBlocksRetry(ctx, nextStart, timeout) {
		return 0, false
	}
	return delay, true
}

func (p *lockCheckingPoster) validityBlocksRetry(nextStart time.Time, timeout time.Duration) bool {
	if p.lastKnownLockValidUntil.IsZero() {
		return false
	}
	return !nextStart.Add(timeout).Before(p.lastKnownLockValidUntil.Add(-lockCheckMargin))
}

func (p *lockCheckingPoster) deadlineBlocksRetry(
	ctx context.Context,
	nextStart time.Time,
	timeout time.Duration,
) bool {
	finish := nextStart.Add(timeout)
	if p.cfg.JobDeadline != nil && !finish.Before(p.cfg.JobDeadline()) {
		return true
	}
	if deadline, ok := ctx.Deadline(); ok && !finish.Before(deadline) {
		return true
	}
	return false
}

// checkOnce performs a single check request and classifies the answer. A 200
// is a clear answer; anything else is a check error.
func (p *lockCheckingPoster) checkOnce(
	ctx context.Context,
	timeout time.Duration,
) lockCheckAttempt {
	parsed, err := p.fetchLock(ctx, timeout)
	if err != nil {
		return lockCheckAttempt{outcome: lockCheckOutcomeError}
	}
	if parsed.LockID != p.cfg.LockID {
		return lockCheckAttempt{
			outcome: lockCheckOutcomeClearFailure,
			reason:  "lock_id_mismatch",
		}
	}
	validUntil, err := time.Parse(time.RFC3339, parsed.LockValidUntil)
	if err != nil {
		return lockCheckAttempt{
			outcome: lockCheckOutcomeClearFailure,
			reason:  "lock_expired",
		}
	}
	now := p.cfg.Now.Now().Time()
	if !validUntil.After(now.Add(lockCheckMargin)) {
		return lockCheckAttempt{
			outcome: lockCheckOutcomeClearFailure,
			reason:  "lock_expired",
		}
	}
	return lockCheckAttempt{
		outcome:    lockCheckOutcomePass,
		validUntil: validUntil,
	}
}

// fetchLock performs the GET against the vault-api check URL. Errors never
// include request headers, so the gateway secret cannot leak through them.
func (p *lockCheckingPoster) fetchLock(
	ctx context.Context,
	timeout time.Duration,
) (*lockCheckResponse, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, p.cfg.URL, nil)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "create lock check request")
	}
	req.Header.Set("X-Gateway-Secret", p.cfg.Secret)
	req.Header.Set("X-Gateway-Initator", lockCheckInitiator)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "lock check request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf(ctx, "lock check unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read lock check response")
	}
	var parsed lockCheckResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, errors.Wrapf(ctx, err, "parse lock check response")
	}
	return &parsed, nil
}

func (p *lockCheckingPoster) logFailed(reason string) {
	glog.Warningf("lock-check: failed task=%s reason=%s", p.cfg.TaskID, reason)
}

// lockCheckRetryDelay returns the wait before the retry at attempt (0-based):
// 10, 20, 40, 80, 160, 240 s and 240 s thereafter.
func lockCheckRetryDelay(attempt int) time.Duration {
	switch attempt {
	case 0:
		return 10 * time.Second
	case 1:
		return 20 * time.Second
	case 2:
		return 40 * time.Second
	case 3:
		return 80 * time.Second
	case 4:
		return 160 * time.Second
	default:
		return 240 * time.Second
	}
}

func waitForLockCheckRetry(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return errors.Wrap(ctx, ctx.Err(), "wait for lock check retry")
	case <-timer.C:
		return nil
	}
}

func lockCheckFailureResult(reason string) PostResult {
	return PostResult{
		Outcome:      "failed",
		FailureStep:  "lock_check",
		Class:        ErrorClassPermanent,
		ErrorMessage: "lock_check_lost: " + reason,
	}
}

// Post gates the review post behind the lock check.
func (p *lockCheckingPoster) Post(ctx context.Context, req PostRequest) PostResult {
	if reason := p.gate(ctx); reason != "" {
		return lockCheckFailureResult(reason)
	}
	return p.next.Post(ctx, req)
}

// PostLGTM gates the LGTM comment behind the lock check.
func (p *lockCheckingPoster) PostLGTM(
	ctx context.Context,
	pr prurl.PRInfo,
	headSHA, workDir, botLogin string,
) PostResult {
	if reason := p.gate(ctx); reason != "" {
		return lockCheckFailureResult(reason)
	}
	return p.next.PostLGTM(ctx, pr, headSHA, workDir, botLogin)
}

// PostOverrideApprove gates the override approval behind the lock check.
func (p *lockCheckingPoster) PostOverrideApprove(
	ctx context.Context,
	pr prurl.PRInfo,
	headSHA, body string,
) PostResult {
	if reason := p.gate(ctx); reason != "" {
		return lockCheckFailureResult(reason)
	}
	return p.next.PostOverrideApprove(ctx, pr, headSHA, body)
}

// PostFailureMarker gates the failure marker behind the lock check.
func (p *lockCheckingPoster) PostFailureMarker(
	ctx context.Context,
	pr prurl.PRInfo,
	headSHA, outcome, reason, runID string,
) PostResult {
	if gateReason := p.gate(ctx); gateReason != "" {
		return lockCheckFailureResult(gateReason)
	}
	return p.next.PostFailureMarker(ctx, pr, headSHA, outcome, reason, runID)
}

// DismissCurrentReview gates the dismissal comment behind the lock check.
func (p *lockCheckingPoster) DismissCurrentReview(
	ctx context.Context,
	pr prurl.PRInfo,
	headSHA string,
	hallucinations []Hallucination,
) PostResult {
	if reason := p.gate(ctx); reason != "" {
		return lockCheckFailureResult(reason)
	}
	return p.next.DismissCurrentReview(ctx, pr, headSHA, hallucinations)
}
