// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics_test

import (
	stderrors "errors"
	"io"
	"net/http"
	"strings"

	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

const (
	testCredential = "3798945"
	testCluster    = "nuke-prod"
)

// counterValue returns the value of the series matching name and labels and
// whether the series exists at all (a pre-initialised series reads 0).
func counterValue(
	registry *prometheus.Registry,
	name string,
	labels map[string]string,
) (float64, bool) {
	families, err := registry.Gather()
	Expect(err).NotTo(HaveOccurred())
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			if labelsMatch(metric.GetLabel(), labels) {
				return metric.GetCounter().GetValue(), true
			}
		}
	}
	return 0, false
}

func labelsMatch(pairs []*dto.LabelPair, want map[string]string) bool {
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

func callsValue(
	registry *prometheus.Registry,
	bucket, outcome string,
) (float64, bool) {
	return counterValue(registry, "github_api_calls_total", map[string]string{
		"service":    githubapimetrics.ServiceName,
		"credential": testCredential,
		"bucket":     bucket,
		"outcome":    outcome,
		"cluster":    testCluster,
	})
}

func rateLimitedValue(registry *prometheus.Registry, bucket, class string) (float64, bool) {
	return counterValue(registry, "github_api_rate_limited_total", map[string]string{
		"service":    githubapimetrics.ServiceName,
		"credential": testCredential,
		"bucket":     bucket,
		"class":      class,
		"cluster":    testCluster,
	})
}

func mustRequest(rawURL string) *http.Request {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	Expect(err).NotTo(HaveOccurred())
	return req
}

type fakeRoundTripper struct {
	status int
	header http.Header
	body   string
	err    error
	calls  int
}

func (f *fakeRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	header := f.header
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{
		StatusCode: f.status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(f.body)),
	}, nil
}

var _ = Describe("Bucket", func() {
	DescribeTable(
		"derives the bucket from the request path only",
		func(req *http.Request, want string) {
			Expect(githubapimetrics.Bucket(req)).To(Equal(want))
		},
		Entry("search prefix", mustRequest("https://api.github.com/search/issues"), "search"),
		Entry(
			"enterprise search prefix",
			mustRequest("https://ghe.example.com/api/v3/search/issues"),
			"search",
		),
		Entry("graphql exact", mustRequest("https://api.github.com/graphql"), "graphql"),
		Entry("core pulls path", mustRequest("https://api.github.com/repos/o/r/pulls"), "core"),
		Entry("core rate_limit path", mustRequest("https://api.github.com/rate_limit"), "core"),
		Entry(
			"search without trailing slash is core",
			mustRequest("https://api.github.com/search"),
			"core",
		),
		Entry(
			"graphql with a suffix is core",
			mustRequest("https://api.github.com/graphql/x"),
			"core",
		),
		Entry("nil request is core", nil, "core"),
	)
})

var _ = Describe("BucketForArgs", func() {
	DescribeTable(
		"derives the bucket from the gh subcommand arguments",
		func(args []string, wantBucket string, wantCounted bool) {
			bucket, counted := githubapimetrics.BucketForArgs(args)
			Expect(bucket).To(Equal(wantBucket))
			Expect(counted).To(Equal(wantCounted))
		},
		Entry("pr view is core", []string{"pr", "view", "1", "--repo", "o/r"}, "core", true),
		Entry("pr comment is core", []string{"pr", "comment", "1"}, "core", true),
		Entry("pr diff is core", []string{"pr", "diff", "url"}, "core", true),
		Entry("pr review is core", []string{"pr", "review", "1", "--approve"}, "core", true),
		Entry("search subcommand is search", []string{"search", "issues", "q"}, "search", true),
		Entry("api search endpoint is search", []string{"api", "/search/issues"}, "search", true),
		Entry(
			"api graphql is graphql",
			[]string{"api", "graphql", "-f", "query=x"},
			"graphql",
			true,
		),
		Entry("api repos endpoint is core", []string{"api", "/repos/o/r"}, "core", true),
		Entry("auth setup-git is not counted", []string{"auth", "setup-git"}, "", false),
		Entry("empty args is core", nil, "core", true),
	)
})

var _ = Describe("Credential", func() {
	It("formats a positive App id as a decimal string", func() {
		Expect(githubapimetrics.Credential(3798945)).To(Equal("3798945"))
	})

	It("returns anonymous for a non-positive App id and never an empty string", func() {
		Expect(githubapimetrics.Credential(0)).To(Equal("anonymous"))
		Expect(githubapimetrics.Credential(-1)).To(Equal("anonymous"))
	})
})

var _ = Describe("Metrics", func() {
	var (
		registry   *prometheus.Registry
		apiMetrics githubapimetrics.Metrics
	)

	BeforeEach(func() {
		registry = prometheus.NewRegistry()
		apiMetrics = githubapimetrics.New(registry, testCredential, testCluster)
	})

	It("pre-initialises every bounded label combination at zero", func() {
		for _, bucket := range []string{"core", "search", "graphql"} {
			for _, outcome := range []string{"success", "error"} {
				value, found := callsValue(registry, bucket, outcome)
				Expect(found).To(BeTrue(), "calls %s/%s", bucket, outcome)
				Expect(value).To(Equal(float64(0)))
			}
			for _, class := range []string{"primary", "secondary", "unclassified"} {
				value, found := rateLimitedValue(registry, bucket, class)
				Expect(found).To(BeTrue(), "rate_limited %s/%s", bucket, class)
				Expect(value).To(Equal(float64(0)))
			}
		}
	})

	It("counts an api.github.com request as core success", func() {
		base := &fakeRoundTripper{status: http.StatusOK}
		transport := apiMetrics.CountingTransport(base)
		req := mustRequest("https://api.github.com/repos/o/r/pulls")
		resp, err := transport.RoundTrip(req)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Body.Close()).To(Succeed())

		value, _ := callsValue(registry, "core", "success")
		Expect(value).To(Equal(float64(1)))
	})

	It("derives search and graphql from the request path", func() {
		base := &fakeRoundTripper{status: http.StatusOK}
		transport := apiMetrics.CountingTransport(base)
		for _, rawURL := range []string{
			"https://api.github.com/search/issues?q=x",
			"https://api.github.com/graphql",
		} {
			req := mustRequest(rawURL)
			resp, err := transport.RoundTrip(req)
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.Body.Close()).To(Succeed())
		}

		searchValue, _ := callsValue(registry, "search", "success")
		Expect(searchValue).To(Equal(float64(1)))
		graphqlValue, _ := callsValue(registry, "graphql", "success")
		Expect(graphqlValue).To(Equal(float64(1)))
	})

	It("counts a non-GitHub host as nothing", func() {
		base := &fakeRoundTripper{status: http.StatusOK}
		transport := apiMetrics.CountingTransport(base)
		req := mustRequest("https://forgejo.example.com/api/v1/repos/o/r")
		resp, err := transport.RoundTrip(req)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Body.Close()).To(Succeed())

		for _, bucket := range []string{"core", "search", "graphql"} {
			value, _ := callsValue(registry, bucket, "success")
			Expect(value).To(Equal(float64(0)), bucket)
		}
	})

	It("counts a github.com host", func() {
		base := &fakeRoundTripper{status: http.StatusOK}
		transport := apiMetrics.CountingTransport(base)
		req := mustRequest("https://github.com/bborbe/repo")
		resp, err := transport.RoundTrip(req)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Body.Close()).To(Succeed())

		value, _ := callsValue(registry, "core", "success")
		Expect(value).To(Equal(float64(1)))
	})

	DescribeTable(
		"counts status outcomes and rate limiting",
		func(status int, header http.Header, wantClass string) {
			base := &fakeRoundTripper{status: status, header: header}
			transport := apiMetrics.CountingTransport(base)
			resp, err := transport.RoundTrip(mustRequest("https://api.github.com/repos/o/r/pulls"))
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.Body.Close()).To(Succeed())

			for _, class := range []string{"primary", "secondary", "unclassified"} {
				want := float64(0)
				if class == wantClass {
					want = 1
				}
				rateLimited, _ := rateLimitedValue(registry, "core", class)
				Expect(rateLimited).To(Equal(want))
			}
			if status < 400 {
				value, _ := callsValue(registry, "core", "success")
				Expect(value).To(Equal(float64(1)))
			} else {
				value, _ := callsValue(registry, "core", "error")
				Expect(value).To(Equal(float64(1)))
			}
		},
		Entry("200 is success", http.StatusOK, nil, ""),
		Entry("404 is an error but not rate limited", http.StatusNotFound, nil, ""),
		Entry("429 is rate limited", http.StatusTooManyRequests, nil, "unclassified"),
		Entry("403 with exhausted quota is rate limited", http.StatusForbidden,
			http.Header{"X-Ratelimit-Remaining": []string{"0"}}, "primary"),
		Entry("403 with retry-after is rate limited", http.StatusForbidden,
			http.Header{"Retry-After": []string{"60"}}, "secondary"),
		Entry("403 with remaining quota is not rate limited", http.StatusForbidden,
			http.Header{"X-Ratelimit-Remaining": []string{"4999"}}, ""),
	)

	It("leaves the response body readable for the caller after classifying", func() {
		const body = `{"message":"API rate limit exceeded"}`
		base := &fakeRoundTripper{
			status: http.StatusTooManyRequests,
			header: http.Header{"X-Ratelimit-Remaining": []string{"0"}},
			body:   body,
		}
		transport := apiMetrics.CountingTransport(base)
		resp, err := transport.RoundTrip(mustRequest("https://api.github.com/repos/o/r/pulls"))
		Expect(err).NotTo(HaveOccurred())

		read, readErr := io.ReadAll(resp.Body)
		Expect(readErr).NotTo(HaveOccurred())
		Expect(string(read)).To(Equal(body))
		Expect(resp.Body.Close()).To(Succeed())

		rateLimited, _ := rateLimitedValue(registry, "core", "primary")
		Expect(rateLimited).To(Equal(float64(1)))
	})

	It("counts a transport error as an error call and never as rate limited", func() {
		base := &fakeRoundTripper{err: stderrors.New("connection refused")}
		transport := apiMetrics.CountingTransport(base)
		resp, err := transport.RoundTrip(mustRequest("https://api.github.com/search/issues"))
		Expect(err).To(HaveOccurred())
		Expect(resp).To(BeNil())

		value, _ := callsValue(registry, "search", "error")
		Expect(value).To(Equal(float64(1)))
		rateLimited, _ := rateLimitedValue(registry, "search", "unclassified")
		Expect(rateLimited).To(Equal(float64(0)))
	})

	It("does not double-count when the same transport is wrapped twice", func() {
		base := &fakeRoundTripper{status: http.StatusOK}
		first := apiMetrics.CountingTransport(base)
		second := apiMetrics.CountingTransport(first)
		Expect(second).To(BeIdenticalTo(first))

		resp, err := second.RoundTrip(mustRequest("https://api.github.com/repos/o/r/pulls"))
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Body.Close()).To(Succeed())

		value, _ := callsValue(registry, "core", "success")
		Expect(value).To(Equal(float64(1)))
	})

	It("leaves the transport unwrapped for Noop and OrNoop(nil)", func() {
		base := &fakeRoundTripper{status: http.StatusOK}
		Expect(githubapimetrics.Noop().CountingTransport(base)).To(BeIdenticalTo(base))
		Expect(githubapimetrics.OrNoop(nil).CountingTransport(base)).To(BeIdenticalTo(base))
		Expect(
			githubapimetrics.OrNoop(apiMetrics).CountingTransport(base),
		).NotTo(BeIdenticalTo(base))
	})
})
