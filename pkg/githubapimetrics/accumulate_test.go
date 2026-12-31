// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
)

const pushgatewayMetrics = `# HELP github_api_calls_total Total GitHub API calls
# TYPE github_api_calls_total counter
github_api_calls_total{agent="pr-reviewer-agent",bucket="core",cluster="nuke-prod",credential="3798945",instance="",job="agent_job_pr_reviewer_agent",outcome="success",service="github-pr-review-agent",task_type="pr-review"} 97
github_api_calls_total{agent="pr-reviewer-agent",bucket="core",cluster="nuke-prod",credential="3798945",instance="",job="agent_job_pr_reviewer_agent",outcome="error",service="github-pr-review-agent",task_type="pr-review"} 4
github_api_calls_total{agent="pr-reviewer-agent",bucket="core",cluster="nuke-prod",credential="3798945",instance="",job="agent_job_pr_reviewer_agent",outcome="success",service="github-pr-review-agent",task_type="healthcheck"} 7
github_api_calls_total{agent="other-agent",bucket="core",cluster="nuke-prod",credential="999",instance="",job="agent_job_pr_reviewer_agent",outcome="success",service="github-pr-review-agent",task_type="pr-review"} 50
# HELP github_api_rate_limited_total Total GitHub API responses rejected by rate limiting
# TYPE github_api_rate_limited_total counter
github_api_rate_limited_total{agent="pr-reviewer-agent",bucket="core",class="unclassified",cluster="nuke-prod",credential="3798945",instance="",job="agent_job_pr_reviewer_agent",service="github-pr-review-agent",task_type="pr-review"} 2
`

func accumulateGroupMatch() map[string]string {
	return map[string]string{
		"job":       "agent_job_pr_reviewer_agent",
		"agent":     "pr-reviewer-agent",
		"task_type": "pr-review",
	}
}

var _ = Describe("Previous counter accumulation", func() {
	It("reads only the previous values pushed under the matching group", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.URL.Path).To(Equal("/metrics"))
			_, _ = w.Write([]byte(pushgatewayMetrics))
		}))
		DeferCleanup(srv.Close)

		previous, err := githubapimetrics.ReadPreviousCounters(
			context.Background(), srv.Client(), srv.URL, accumulateGroupMatch(),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(previous.Calls).To(ConsistOf(
			githubapimetrics.CounterValue{Bucket: "core", Outcome: "success", Value: 97},
			githubapimetrics.CounterValue{Bucket: "core", Outcome: "error", Value: 4},
		))
		Expect(previous.RateLimited).To(ConsistOf(
			githubapimetrics.CounterValue{Bucket: "core", Class: "unclassified", Value: 2},
		))
	})

	It("adds the previous values to this run's counters so the next push is cumulative", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(pushgatewayMetrics))
		}))
		DeferCleanup(srv.Close)

		registry := prometheus.NewRegistry()
		metrics := githubapimetrics.New(registry, testCredential, testCluster)
		metrics.IncCall("core", "success")
		metrics.IncCall("core", "success")
		metrics.IncCall("core", "error")
		metrics.IncRateLimited("core", "unclassified")

		Expect(githubapimetrics.AccumulatePreviousCounters(
			context.Background(), srv.Client(), srv.URL, accumulateGroupMatch(), metrics,
		)).To(Succeed())

		value, ok := callsValue(registry, "core", "success")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal(99.0))
		value, ok = callsValue(registry, "core", "error")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal(5.0))
		value, ok = rateLimitedValue(registry, "core", "unclassified")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal(3.0))
	})

	It(
		"returns an error when the pushgateway answers non-200 and leaves the counts unchanged",
		func() {
			srv := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
				}),
			)
			DeferCleanup(srv.Close)

			registry := prometheus.NewRegistry()
			metrics := githubapimetrics.New(registry, testCredential, testCluster)
			metrics.IncCall("core", "success")

			err := githubapimetrics.AccumulatePreviousCounters(
				context.Background(), srv.Client(), srv.URL, accumulateGroupMatch(), metrics,
			)
			Expect(err).To(HaveOccurred())
			value, ok := callsValue(registry, "core", "success")
			Expect(ok).To(BeTrue())
			Expect(value).To(Equal(1.0))
		},
	)
})
