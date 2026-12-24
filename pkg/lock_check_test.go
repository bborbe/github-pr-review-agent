// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	agentlib "github.com/bborbe/agent"
	"github.com/bborbe/github-pr-review-agent/mocks"
	pkg "github.com/bborbe/github-pr-review-agent/pkg"
	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/maintainer/prurl"
)

const (
	lockTestOwnID       = "lock-own"
	lockTestSecret      = "lock-secret-value"
	lockTestTaskID      = "lock-task-1"
	lockTestInitiator   = "github-pr-review-agent"
	lockTestPRURL       = "https://github.com/bborbe/maintainer/pull/2"
	lockTestReviewBody  = "LGTM. All checks pass.\n\n{\"verdict\":\"approve\",\"reason\":\"LGTM\"}"
	lockTestTimeoutWait = 15 * time.Second
)

// lockTestClock is an injectable clock whose time only moves when the fake
// Wait advances it, so the retry schedule is deterministic and tests never sleep.
type lockTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func newLockTestClock(now time.Time) *lockTestClock {
	return &lockTestClock{now: now}
}

func (c *lockTestClock) Now() libtime.DateTime {
	c.mu.Lock()
	defer c.mu.Unlock()
	return libtime.DateTime(c.now)
}

func (c *lockTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *lockTestClock) Current() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// lockTestWaiter records every requested delay and advances the fake clock by it.
type lockTestWaiter struct {
	mu     sync.Mutex
	clock  *lockTestClock
	delays []time.Duration
}

func (w *lockTestWaiter) Wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	w.mu.Lock()
	w.delays = append(w.delays, d)
	w.mu.Unlock()
	w.clock.Advance(d)
	return nil
}

func (w *lockTestWaiter) Delays() []time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]time.Duration, len(w.delays))
	copy(out, w.delays)
	return out
}

type lockCheckRecordedRequest struct {
	initiator string
	secret    string
	headers   map[string][]string
}

func newLockCheckTestServer(
	respond func(attempt int) (int, string),
) (*httptest.Server, func() int, func() []lockCheckRecordedRequest) {
	var mu sync.Mutex
	var requests []lockCheckRecordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempt := len(requests)
		headers := make(map[string][]string, len(r.Header))
		for k, v := range r.Header {
			headers[k] = append([]string(nil), v...)
		}
		requests = append(requests, lockCheckRecordedRequest{
			initiator: r.Header.Get("X-Gateway-Initator"),
			secret:    r.Header.Get("X-Gateway-Secret"),
			headers:   headers,
		})
		mu.Unlock()
		status, body := respond(attempt)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(requests)
	}
	snapshot := func() []lockCheckRecordedRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]lockCheckRecordedRequest, len(requests))
		copy(out, requests)
		return out
	}
	return server, count, snapshot
}

func lockResponseJSON(lockID string, validUntil time.Time) string {
	return fmt.Sprintf(
		`{"task_id":"task-1","path":"tasks/task-1.md","lock_id":%q,`+
			`"lock_valid_until":%q,"lock_job":"job-1","status":"in_progress","phase":"execution"}`,
		lockID,
		validUntil.UTC().Format(time.RFC3339),
	)
}

func newLockCheckTestConfig(
	url string,
	clock *lockTestClock,
	waiter *lockTestWaiter,
) pkg.LockCheckConfig {
	return pkg.LockCheckConfig{
		URL:     url,
		LockID:  lockTestOwnID,
		Secret:  lockTestSecret,
		TaskID:  lockTestTaskID,
		Timeout: libtime.Duration(lockTestTimeoutWait),
		Now:     clock,
		Wait:    waiter.Wait,
	}
}

var _ = Describe("Lock-checking PrPoster", func() {
	var (
		ctx    context.Context
		base   time.Time
		prInfo prurl.PRInfo
	)

	BeforeEach(func() {
		ctx = context.Background()
		base = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
		prInfo = prurl.PRInfo{Owner: "bborbe", Repo: "maintainer", Number: 2}
	})

	Context("when the Lock check passes", func() {
		var (
			server *httptest.Server
			count  func() int
			cfg    pkg.LockCheckConfig
		)

		BeforeEach(func() {
			server, count, _ = newLockCheckTestServer(func(int) (int, string) {
				return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(time.Hour))
			})
			DeferCleanup(server.Close)
			clock := newLockTestClock(base)
			waiter := &lockTestWaiter{clock: clock}
			cfg = newLockCheckTestConfig(server.URL, clock, waiter)
		})

		It("delegates Post exactly once on a passing Lock check", func() {
			next := &mocks.PrPoster{}
			next.PostReturns(pkg.PostResult{Outcome: "success", ReviewID: 42})
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.Post(ctx, pkg.PostRequest{})

			Expect(result.Outcome).To(Equal("success"))
			Expect(result.ReviewID).To(Equal(int64(42)))
			Expect(next.PostCallCount()).To(Equal(1))
			Expect(count()).To(Equal(1))
		})

		It("delegates PostOverrideApprove once on a passing Lock check", func() {
			next := &mocks.PrPoster{}
			next.PostOverrideApproveReturns(pkg.PostResult{Outcome: "success"})
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.PostOverrideApprove(ctx, prInfo, "sha", "body")

			Expect(result.Outcome).To(Equal("success"))
			Expect(next.PostOverrideApproveCallCount()).To(Equal(1))
			Expect(count()).To(Equal(1))
		})

		It("delegates DismissCurrentReview once on a passing Lock check", func() {
			next := &mocks.PrPoster{}
			next.DismissCurrentReviewReturns(pkg.PostResult{Outcome: "success"})
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.DismissCurrentReview(ctx, prInfo, "sha", nil)

			Expect(result.Outcome).To(Equal("success"))
			Expect(next.DismissCurrentReviewCallCount()).To(Equal(1))
			Expect(count()).To(Equal(1))
		})

		It("delegates PostFailureMarker once on a passing Lock check", func() {
			next := &mocks.PrPoster{}
			next.PostFailureMarkerReturns(pkg.PostResult{Outcome: "success"})
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run")

			Expect(result.Outcome).To(Equal("success"))
			Expect(next.PostFailureMarkerCallCount()).To(Equal(1))
			Expect(count()).To(Equal(1))
		})

		It("delegates PostLGTM once on a passing Lock check", func() {
			next := &mocks.PrPoster{}
			next.PostLGTMReturns(pkg.PostResult{Outcome: "success"})
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.PostLGTM(ctx, prInfo, "sha", "", "bot")

			Expect(result.Outcome).To(Equal("success"))
			Expect(next.PostLGTMCallCount()).To(Equal(1))
			Expect(count()).To(Equal(1))
		})
	})

	DescribeTable("fails closed with lock_id_mismatch for another or empty Lock id",
		func(remoteLockID string) {
			server, count, _ := newLockCheckTestServer(func(int) (int, string) {
				return http.StatusOK, lockResponseJSON(remoteLockID, base.Add(time.Hour))
			})
			DeferCleanup(server.Close)
			clock := newLockTestClock(base)
			waiter := &lockTestWaiter{clock: clock}
			cfg := newLockCheckTestConfig(server.URL, clock, waiter)
			next := &mocks.PrPoster{}
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.Post(ctx, pkg.PostRequest{})

			Expect(result.Outcome).To(Equal("failed"))
			Expect(result.FailureStep).To(Equal("lock_check"))
			Expect(result.Class).To(Equal(pkg.ErrorClassPermanent))
			Expect(result.ErrorMessage).To(HavePrefix("lock_check_lost: lock_id_mismatch"))
			Expect(next.PostCallCount()).To(Equal(0))
			Expect(count()).To(Equal(1))
			Expect(waiter.Delays()).To(BeEmpty())
		},
		Entry("another Lock id", "lock-other"),
		Entry("empty Lock id", ""),
	)

	DescribeTable("fails closed with lock_expired for an expired or unparseable Lock validity",
		func(validUntil func(time.Time) string) {
			server, count, _ := newLockCheckTestServer(func(int) (int, string) {
				return http.StatusOK, fmt.Sprintf(
					`{"lock_id":%q,"lock_valid_until":%q}`,
					lockTestOwnID,
					validUntil(base),
				)
			})
			DeferCleanup(server.Close)
			clock := newLockTestClock(base)
			waiter := &lockTestWaiter{clock: clock}
			cfg := newLockCheckTestConfig(server.URL, clock, waiter)
			next := &mocks.PrPoster{}
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.Post(ctx, pkg.PostRequest{})

			Expect(result.Outcome).To(Equal("failed"))
			Expect(result.FailureStep).To(Equal("lock_check"))
			Expect(result.Class).To(Equal(pkg.ErrorClassPermanent))
			Expect(result.ErrorMessage).To(HavePrefix("lock_check_lost: lock_expired"))
			Expect(next.PostCallCount()).To(Equal(0))
			Expect(count()).To(Equal(1))
			Expect(waiter.Delays()).To(BeEmpty())
		},
		Entry(
			"Lock validity exactly at now+120s",
			func(base time.Time) string {
				return base.Add(120 * time.Second).UTC().Format(time.RFC3339)
			},
		),
		Entry(
			"Lock validity before now+120s",
			func(base time.Time) string {
				return base.Add(60 * time.Second).UTC().Format(time.RFC3339)
			},
		),
		Entry("unparseable Lock validity", func(time.Time) string {
			return "not-a-timestamp"
		}),
	)

	It("retries a failing Lock check at +10s and +30s and posts once on a passing answer", func() {
		server, count, _ := newLockCheckTestServer(func(attempt int) (int, string) {
			if attempt < 2 {
				return http.StatusServiceUnavailable, "upstream unavailable"
			}
			return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(time.Hour))
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		next := &mocks.PrPoster{}
		next.PostReturns(pkg.PostResult{Outcome: "success", ReviewID: 7})
		poster := pkg.NewLockCheckingPoster(next, cfg)

		result := poster.Post(ctx, pkg.PostRequest{})

		Expect(result.Outcome).To(Equal("success"))
		Expect(next.PostCallCount()).To(Equal(1))
		Expect(count()).To(Equal(3))
		Expect(waiter.Delays()).To(Equal([]time.Duration{
			10 * time.Second, 20 * time.Second,
		}))
		Expect(clock.Current()).To(Equal(base.Add(30 * time.Second)))
	})

	It("stops retrying when the Lock check returns 200 with another lock_id", func() {
		server, count, _ := newLockCheckTestServer(func(attempt int) (int, string) {
			if attempt == 0 {
				return http.StatusServiceUnavailable, "upstream unavailable"
			}
			return http.StatusOK, lockResponseJSON("lock-other", base.Add(time.Hour))
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, cfg)

		result := poster.Post(ctx, pkg.PostRequest{})

		Expect(result.ErrorMessage).To(HavePrefix("lock_check_lost: lock_id_mismatch"))
		Expect(next.PostCallCount()).To(Equal(0))
		Expect(count()).To(Equal(2))
		Expect(waiter.Delays()).To(Equal([]time.Duration{10 * time.Second}))
	})

	DescribeTable("exhausts Lock check retries at 10, 30, 70, 150, 310 and 550 seconds",
		func(name string, respond func(int) (int, string)) {
			server, count, _ := newLockCheckTestServer(respond)
			DeferCleanup(server.Close)
			clock := newLockTestClock(base)
			waiter := &lockTestWaiter{clock: clock}
			cfg := newLockCheckTestConfig(server.URL, clock, waiter)
			next := &mocks.PrPoster{}
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.Post(ctx, pkg.PostRequest{})

			Expect(result.Outcome).To(Equal("failed"))
			Expect(result.FailureStep).To(Equal("lock_check"))
			Expect(result.Class).To(Equal(pkg.ErrorClassPermanent))
			Expect(result.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
			Expect(next.PostCallCount()).To(Equal(0))
			Expect(count()).To(Equal(7))
			Expect(waiter.Delays()).To(Equal([]time.Duration{
				10 * time.Second,
				20 * time.Second,
				40 * time.Second,
				80 * time.Second,
				160 * time.Second,
				240 * time.Second,
			}))
			Expect(clock.Current()).To(Equal(base.Add(550 * time.Second)))
		},
		Entry("503 on every Lock check", "503", func(int) (int, string) {
			return http.StatusServiceUnavailable, "upstream unavailable"
		}),
		Entry("unparseable body on every Lock check", "unparseable", func(int) (int, string) {
			return http.StatusOK, "not-json"
		}),
	)

	It("exhausts Lock check retries when each attempt times out", func() {
		server, count, _ := newLockCheckTestServer(func(int) (int, string) {
			time.Sleep(80 * time.Millisecond)
			return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(time.Hour))
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		cfg.Timeout = libtime.Duration(20 * time.Millisecond)
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, cfg)

		result := poster.Post(ctx, pkg.PostRequest{})

		Expect(result.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
		Expect(next.PostCallCount()).To(Equal(0))
		Expect(count()).To(Equal(7))
		Expect(waiter.Delays()).To(Equal([]time.Duration{
			10 * time.Second,
			20 * time.Second,
			40 * time.Second,
			80 * time.Second,
			160 * time.Second,
			240 * time.Second,
		}))
	})

	It("exhausts Lock check retries when the check server is unreachable", func() {
		server, _, _ := newLockCheckTestServer(func(int) (int, string) {
			return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(time.Hour))
		})
		url := server.URL
		server.Close()
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(url, clock, waiter)
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, cfg)

		result := poster.Post(ctx, pkg.PostRequest{})

		Expect(result.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
		Expect(next.PostCallCount()).To(Equal(0))
		Expect(waiter.Delays()).To(HaveLen(6))
	})

	It("stops retrying when the last passing Lock validity cannot cover the next attempt", func() {
		server, count, _ := newLockCheckTestServer(func(attempt int) (int, string) {
			if attempt == 0 {
				return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(135*time.Second))
			}
			return http.StatusServiceUnavailable, "upstream unavailable"
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		next := &mocks.PrPoster{}
		next.PostReturns(pkg.PostResult{Outcome: "success"})
		poster := pkg.NewLockCheckingPoster(next, cfg)

		first := poster.Post(ctx, pkg.PostRequest{})
		Expect(first.Outcome).To(Equal("success"))
		Expect(count()).To(Equal(1))

		second := poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run")

		Expect(second.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
		Expect(next.PostFailureMarkerCallCount()).To(Equal(0))
		Expect(count()).To(Equal(2))
		Expect(waiter.Delays()).To(BeEmpty())
	})

	It("stops retrying when the job deadline is too close for the next Lock check", func() {
		server, count, _ := newLockCheckTestServer(func(int) (int, string) {
			return http.StatusServiceUnavailable, "upstream unavailable"
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		cfg.JobDeadline = func() time.Time { return base.Add(20 * time.Second) }
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, cfg)

		result := poster.Post(ctx, pkg.PostRequest{})

		Expect(result.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
		Expect(next.PostCallCount()).To(Equal(0))
		Expect(count()).To(Equal(1))
		Expect(waiter.Delays()).To(BeEmpty())
	})

	It(
		"stops retrying when the Post context deadline is too close for the next Lock check",
		func() {
			realBase := time.Now().UTC()
			server, count, _ := newLockCheckTestServer(func(int) (int, string) {
				return http.StatusServiceUnavailable, "upstream unavailable"
			})
			DeferCleanup(server.Close)
			clock := newLockTestClock(realBase)
			waiter := &lockTestWaiter{clock: clock}
			cfg := newLockCheckTestConfig(server.URL, clock, waiter)
			next := &mocks.PrPoster{}
			poster := pkg.NewLockCheckingPoster(next, cfg)
			deadlineCtx, cancel := context.WithDeadline(ctx, realBase.Add(20*time.Second))
			DeferCleanup(cancel)

			result := poster.Post(deadlineCtx, pkg.PostRequest{})

			Expect(result.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
			Expect(next.PostCallCount()).To(Equal(0))
			Expect(count()).To(Equal(1))
			Expect(waiter.Delays()).To(BeEmpty())
		},
	)

	It("does not start a fresh Lock retry window on a later PostFailureMarker call", func() {
		server, count, _ := newLockCheckTestServer(func(int) (int, string) {
			return http.StatusServiceUnavailable, "upstream unavailable"
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, cfg)

		first := poster.Post(ctx, pkg.PostRequest{})
		Expect(first.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
		Expect(count()).To(Equal(7))
		Expect(waiter.Delays()).To(HaveLen(6))

		second := poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run")

		Expect(second.ErrorMessage).To(Equal("lock_check_lost: lock_check_error"))
		Expect(next.PostFailureMarkerCallCount()).To(Equal(0))
		Expect(count()).To(Equal(8))
		Expect(waiter.Delays()).To(HaveLen(6))
	})

	It(
		"returns the concrete poster unchanged and makes no Lock check request when disabled",
		func() {
			server, count, _ := newLockCheckTestServer(func(int) (int, string) {
				return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(time.Hour))
			})
			DeferCleanup(server.Close)
			next := &mocks.PrPoster{}
			next.PostReturns(pkg.PostResult{Outcome: "success", ReviewID: 9})

			poster := pkg.NewLockCheckingPoster(next, pkg.LockCheckConfig{})

			Expect(poster).To(BeIdenticalTo(next))
			result := poster.Post(ctx, pkg.PostRequest{})
			Expect(result.Outcome).To(Equal("success"))
			Expect(next.PostCallCount()).To(Equal(1))
			Expect(count()).To(Equal(0))
		},
	)

	DescribeTable("fails closed with lock_check_config when the Lock check config is partial",
		func(cfg pkg.LockCheckConfig) {
			server, count, _ := newLockCheckTestServer(func(int) (int, string) {
				return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(time.Hour))
			})
			DeferCleanup(server.Close)
			if cfg.URL == "" {
				cfg.URL = server.URL
			}
			clock := newLockTestClock(base)
			waiter := &lockTestWaiter{clock: clock}
			cfg.Now = clock
			cfg.Wait = waiter.Wait
			next := &mocks.PrPoster{}
			poster := pkg.NewLockCheckingPoster(next, cfg)

			result := poster.Post(ctx, pkg.PostRequest{})

			Expect(result.Outcome).To(Equal("failed"))
			Expect(result.FailureStep).To(Equal("lock_check"))
			Expect(result.Class).To(Equal(pkg.ErrorClassPermanent))
			Expect(result.ErrorMessage).To(Equal("lock_check_lost: lock_check_config"))
			Expect(next.PostCallCount()).To(Equal(0))
			Expect(count()).To(Equal(0))
			Expect(waiter.Delays()).To(BeEmpty())
		},
		Entry("URL only Lock config", pkg.LockCheckConfig{URL: "http://127.0.0.1:1/check"}),
		Entry("LockID only Lock config", pkg.LockCheckConfig{LockID: lockTestOwnID}),
		Entry("secret only Lock config", pkg.LockCheckConfig{Secret: lockTestSecret}),
		Entry("URL and LockID without secret", pkg.LockCheckConfig{
			URL:    "http://127.0.0.1:1/check",
			LockID: lockTestOwnID,
		}),
	)

	It("delegates none of the Lock-gated poster methods when the check fails", func() {
		server, _, _ := newLockCheckTestServer(func(int) (int, string) {
			return http.StatusOK, lockResponseJSON("lock-other", base.Add(time.Hour))
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, cfg)

		Expect(poster.Post(ctx, pkg.PostRequest{}).FailureStep).To(Equal("lock_check"))
		Expect(poster.PostOverrideApprove(ctx, prInfo, "sha", "body").FailureStep).
			To(Equal("lock_check"))
		Expect(poster.DismissCurrentReview(ctx, prInfo, "sha", nil).FailureStep).
			To(Equal("lock_check"))
		Expect(poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run").
			FailureStep).To(Equal("lock_check"))
		Expect(poster.PostLGTM(ctx, prInfo, "sha", "", "bot").FailureStep).
			To(Equal("lock_check"))

		Expect(next.PostCallCount()).To(Equal(0))
		Expect(next.PostOverrideApproveCallCount()).To(Equal(0))
		Expect(next.DismissCurrentReviewCallCount()).To(Equal(0))
		Expect(next.PostFailureMarkerCallCount()).To(Equal(0))
		Expect(next.PostLGTMCallCount()).To(Equal(0))
	})

	It("sends the Lock check secret only in the gateway header", func() {
		const secret = "lock-secret-distinctive-9f3a"
		server, count, snapshot := newLockCheckTestServer(func(attempt int) (int, string) {
			if attempt == 0 {
				return http.StatusServiceUnavailable, "upstream unavailable"
			}
			return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(time.Hour))
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		cfg.Secret = secret
		next := &mocks.PrPoster{}
		next.PostReturns(pkg.PostResult{Outcome: "success"})
		poster := pkg.NewLockCheckingPoster(next, cfg)

		var result pkg.PostResult
		logs := captureGlog(func() {
			result = poster.Post(ctx, pkg.PostRequest{})
		})

		Expect(result.Outcome).To(Equal("success"))
		Expect(count()).To(Equal(2))
		requests := snapshot()
		Expect(requests).To(HaveLen(2))
		for _, request := range requests {
			Expect(request.initiator).To(Equal(lockTestInitiator))
			Expect(request.secret).To(Equal(secret))
			for name, values := range request.headers {
				if strings.EqualFold(name, "X-Gateway-Secret") {
					continue
				}
				for _, value := range values {
					Expect(value).NotTo(ContainSubstring(secret))
				}
			}
		}
		Expect(logs).NotTo(ContainSubstring(secret))
		Expect(logs).To(ContainSubstring("lock-check: ok task=" + lockTestTaskID))
	})

	It("never leaks the Lock check secret into logs, error messages or diagnostics", func() {
		const secret = "lock-secret-distinctive-5c2b"
		server, _, _ := newLockCheckTestServer(func(int) (int, string) {
			return http.StatusOK, lockResponseJSON("lock-other", base.Add(time.Hour))
		})
		DeferCleanup(server.Close)
		clock := newLockTestClock(base)
		waiter := &lockTestWaiter{clock: clock}
		cfg := newLockCheckTestConfig(server.URL, clock, waiter)
		cfg.Secret = secret
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, cfg)

		md, err := agentlib.ParseMarkdown(ctx, "---\nref: abc123\ntrigger_count: 1\n"+
			"task_identifier: "+lockTestTaskID+"\n---\n\nReview the pull request at "+
			lockTestPRURL+".\n")
		Expect(err).NotTo(HaveOccurred())
		md.ReplaceSection(agentlib.Section{Heading: "## Review", Body: lockTestReviewBody})

		var result *agentlib.Result
		var routeErr error
		logs := captureGlog(func() {
			result, routeErr = pkg.PostAndRouteForTest(
				ctx,
				poster,
				md,
				lockTestPRURL,
				"",
				base,
				true,
			)
		})
		Expect(routeErr).NotTo(HaveOccurred())
		Expect(result.NextPhase).To(Equal("human_review"))

		postResult := poster.Post(ctx, pkg.PostRequest{})
		Expect(postResult.ErrorMessage).NotTo(ContainSubstring(secret))
		Expect(logs).NotTo(ContainSubstring(secret))
		diag, ok := md.FindSection("## Diagnostics")
		Expect(ok).To(BeTrue())
		Expect(diag.Body).NotTo(ContainSubstring(secret))
		rendered, err := md.Marshal(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).NotTo(ContainSubstring(secret))
	})
})

var _ = Describe("Lock check integration through postAndRoute", func() {
	const (
		integrationTaskID = "lock-task-integration"
		taskMD            = "---\nref: abc123\ntrigger_count: 1\ntask_identifier: " +
			integrationTaskID + "\n---\n\nReview the pull request at " +
			lockTestPRURL + ".\n"
	)

	var (
		ctx       context.Context
		base      time.Time
		fixedTime time.Time
	)

	BeforeEach(func() {
		ctx = context.Background()
		base = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
		fixedTime = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	})

	DescribeTable("reports a lost Lock without posting or touching ## Review",
		func(name string, respond func(int) (int, string), reason string) {
			server, _, _ := newLockCheckTestServer(respond)
			DeferCleanup(server.Close)
			clock := newLockTestClock(base)
			waiter := &lockTestWaiter{clock: clock}
			cfg := newLockCheckTestConfig(server.URL, clock, waiter)
			cfg.TaskID = integrationTaskID
			next := &mocks.PrPoster{}
			poster := pkg.NewLockCheckingPoster(next, cfg)

			md, err := agentlib.ParseMarkdown(ctx, taskMD)
			Expect(err).NotTo(HaveOccurred())
			md.ReplaceSection(agentlib.Section{Heading: "## Review", Body: lockTestReviewBody})
			before, ok := md.FindSection("## Review")
			Expect(ok).To(BeTrue())
			beforeBody := before.Body

			var result *agentlib.Result
			var routeErr error
			logs := captureGlog(func() {
				result, routeErr = pkg.PostAndRouteForTest(
					ctx,
					poster,
					md,
					lockTestPRURL,
					"",
					fixedTime,
					true,
				)
			})

			Expect(routeErr).NotTo(HaveOccurred())
			after, ok := md.FindSection("## Review")
			Expect(ok).To(BeTrue())
			Expect(after.Body).To(Equal(beforeBody))
			diag, ok := md.FindSection("## Diagnostics")
			Expect(ok).To(BeTrue())
			Expect(diag.Body).To(ContainSubstring("failure_step: lock_check"))
			Expect(diag.Body).To(ContainSubstring(reason))
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(result.NextPhase).To(Equal("human_review"))
			Expect(result.Message).To(HavePrefix("posting failed: lock_check_lost: "))
			Expect(logs).To(ContainSubstring(
				fmt.Sprintf("lock-check: lost task=%s reason=%s", integrationTaskID, reason),
			))
			Expect(next.PostCallCount()).To(Equal(0))
			Expect(next.PostFailureMarkerCallCount()).To(Equal(0))
		},
		Entry("lock_id_mismatch", "mismatch", func(int) (int, string) {
			return http.StatusOK, lockResponseJSON("lock-other", base.Add(time.Hour))
		}, "lock_id_mismatch"),
		Entry("lock_expired", "expired", func(int) (int, string) {
			return http.StatusOK, lockResponseJSON(lockTestOwnID, base.Add(60*time.Second))
		}, "lock_expired"),
	)

	It("logs the Lock config failure and posts nothing when the config is partial", func() {
		next := &mocks.PrPoster{}
		poster := pkg.NewLockCheckingPoster(next, pkg.LockCheckConfig{
			URL:    "http://127.0.0.1:1/check",
			TaskID: integrationTaskID,
		})

		var result pkg.PostResult
		logs := captureGlog(func() {
			result = poster.Post(ctx, pkg.PostRequest{})
		})

		Expect(result.ErrorMessage).To(Equal("lock_check_lost: lock_check_config"))
		Expect(logs).To(ContainSubstring(
			"lock-check: failed task=" + integrationTaskID + " reason=lock_check_config",
		))
		Expect(next.PostCallCount()).To(Equal(0))
	})
})
