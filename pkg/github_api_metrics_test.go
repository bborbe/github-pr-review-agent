// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"

	agentlib "github.com/bborbe/agent"
	pkg "github.com/bborbe/github-pr-review-agent/pkg"
	"github.com/bborbe/github-pr-review-agent/pkg/factory"
	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/bborbe/maintainer/prurl"
)

const (
	apiMetricsTestCredential = "3798945"
	apiMetricsTestCluster    = "nuke-prod"
)

// githubStubTransport answers the GitHub endpoints the production clients
// call, so the tests can drive the real constructors without network access.
type githubStubTransport struct {
	mu       sync.Mutex
	requests []*http.Request
}

func (t *githubStubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.requests = append(t.requests, req)
	t.mu.Unlock()
	switch {
	case req.URL.Path == "/rate_limit":
		return stubResponse(req, `{"resources":{"core":{"limit":5000,"remaining":4000}}}`), nil
	case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/reviews"):
		return stubResponse(req, `{"id":1}`), nil
	case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/reviews"):
		return stubResponse(
			req,
			`[{"id":1,"user":{"login":"bot"},"commit_id":"sha","state":"COMMENTED"},`+
				`{"id":2,"user":{"login":"bot"},"commit_id":"sha","state":"APPROVED"}]`,
		), nil
	default:
		return stubResponse(req, ``), nil
	}
}

func stubResponse(req *http.Request, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func apiMetricsCounterValue(
	registry *prometheus.Registry,
	name, bucket, outcome string,
) float64 {
	families, err := registry.Gather()
	Expect(err).NotTo(HaveOccurred())
	want := map[string]string{
		"service":    githubapimetrics.ServiceName,
		"credential": apiMetricsTestCredential,
		"bucket":     bucket,
		"outcome":    outcome,
		"cluster":    apiMetricsTestCluster,
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			if apiMetricsLabelsMatch(metric.GetLabel(), want) {
				return metric.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func apiMetricsLabelsMatch(pairs []*dto.LabelPair, want map[string]string) bool {
	if len(pairs) != len(want) {
		return false
	}
	for _, pair := range pairs {
		if want[pair.GetName()] != pair.GetValue() {
			return false
		}
	}
	return true
}

var _ = Describe("GitHub API counters on the production constructors", func() {
	var (
		ctx        context.Context
		registry   *prometheus.Registry
		apiMetrics githubapimetrics.Metrics
		stub       *githubStubTransport
		original   http.RoundTripper
	)

	BeforeEach(func() {
		ctx = context.Background()
		registry = prometheus.NewRegistry()
		apiMetrics = githubapimetrics.New(registry, apiMetricsTestCredential, apiMetricsTestCluster)
		stub = &githubStubTransport{}
		original = http.DefaultTransport
		http.DefaultTransport = stub
		DeferCleanup(func() { http.DefaultTransport = original })
	})

	It("wires the counting transport into the poster, verifier and preflight clients", func() {
		now := libtime.NewCurrentDateTime()
		poster := factory.CreatePrPoster("tok", "bot", now, apiMetrics, pkg.LockCheckConfig{})
		verifier := factory.CreateReviewVerifier("tok", "bot", now, apiMetrics)
		step := pkg.NewGHTokenCheckStepWithURLAndMetricsForTest(
			"tok",
			"https://api.github.com/rate_limit",
			apiMetrics,
		)

		pr := prurl.PRInfo{Owner: "o", Repo: "r", Number: 1}
		poster.PostFailureMarker(ctx, pr, "sha", "failed", "reason", "run")
		verifyResult := verifier.VerifyReview(ctx, pkg.VerifyRequest{
			PR:             pr,
			HeadSHA:        "sha",
			ExpectedStates: []string{"APPROVED"},
		})
		Expect(verifyResult.Found).To(BeTrue())
		stepResult, err := step.Run(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(stepResult.Status).To(Equal(agentlib.AgentStatusDone))

		// PostFailureMarker POSTs one review, the verifier GETs the reviews
		// list and the preflight GETs /rate_limit: three GitHub round trips.
		coreSuccess := apiMetricsCounterValue(
			registry, "github_api_calls_total", "core", "success",
		)
		Expect(coreSuccess).To(Equal(float64(3)))
		Expect(stub.requests).To(HaveLen(3))
		Expect(
			apiMetricsCounterValue(registry, "github_api_calls_total", "core", "error"),
		).To(Equal(float64(0)))
	})

	It("counts requests made through the wrapped http.DefaultTransport (the MintIAT path)", func() {
		// main.go wraps http.DefaultTransport before resolveAuth so
		// githubapp.MintIAT, which passes http.DefaultTransport to
		// ghinstallation, is counted on the same counters.
		http.DefaultTransport = apiMetrics.CountingTransport(http.DefaultTransport)
		client := &http.Client{} // nil Transport -> http.DefaultTransport
		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			"https://api.github.com/app/installations/1/access_tokens",
			nil,
		)
		Expect(err).NotTo(HaveOccurred())
		resp, err := client.Do(req)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Body.Close()).To(Succeed())

		Expect(
			apiMetricsCounterValue(registry, "github_api_calls_total", "core", "success"),
		).To(Equal(float64(1)))
		// A second wrap of the same DefaultTransport must not double-count.
		Expect(
			apiMetrics.CountingTransport(http.DefaultTransport),
		).To(BeIdenticalTo(http.DefaultTransport))
	})

	It("counts a /search/issues request as search and a non-GitHub host as nothing", func() {
		transport := apiMetrics.CountingTransport(stub)

		searchReq, err := http.NewRequestWithContext(
			ctx, http.MethodGet, "https://api.github.com/search/issues?q=x", nil,
		)
		Expect(err).NotTo(HaveOccurred())
		searchResp, err := transport.RoundTrip(searchReq)
		Expect(err).NotTo(HaveOccurred())
		Expect(searchResp.Body.Close()).To(Succeed())
		Expect(
			apiMetricsCounterValue(registry, "github_api_calls_total", "search", "success"),
		).To(Equal(float64(1)))

		forgejoReq, err := http.NewRequestWithContext(
			ctx, http.MethodGet, "https://forgejo.example.com/api/v1/repos/o/r", nil,
		)
		Expect(err).NotTo(HaveOccurred())
		forgejoResp, err := transport.RoundTrip(forgejoReq)
		Expect(err).NotTo(HaveOccurred())
		Expect(forgejoResp.Body.Close()).To(Succeed())
		Expect(
			apiMetricsCounterValue(registry, "github_api_calls_total", "core", "success"),
		).To(Equal(float64(0)))
		Expect(
			apiMetricsCounterValue(registry, "github_api_calls_total", "search", "success"),
		).To(Equal(float64(1)))
	})
})
