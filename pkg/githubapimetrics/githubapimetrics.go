// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package githubapimetrics counts this agent's GitHub API spend on the shared
// github_api_* counters, split by rate-limit bucket.
//
// The agent spends GitHub quota through two boundaries and both feed the same
// series:
//
//   - in-process HTTP: every Go net/http round trip to api.github.com (or
//     github.com) is counted once at the transport, by the bucket the request
//     path spends (search, graphql or core). Non-GitHub hosts (Forgejo,
//     Bitbucket) are not counted.
//   - gh CLI exec: every counted gh subcommand is counted once at the exec
//     boundary, by the bucket its arguments name. The counter measures gh
//     invocations, not the HTTP round trips the child process makes inside one
//     invocation (pagination, retries); non-API subcommands such as
//     gh auth setup-git are not counted.
//
// The counters are registered on the per-run registry the Kubernetes Job
// pushes at exit; there is no /metrics endpoint. The metric names and label
// sets match the series emitted by github-pr-watcher and
// github-build-watcher, so a cross-service query can group by bucket and join
// the agents' spend.
//
// Every bounded label combination is pre-initialised to zero.
package githubapimetrics

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	libhttp "github.com/bborbe/http"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	// BucketCore is the rate-limit bucket for the default REST endpoints.
	BucketCore = "core"
	// BucketSearch is the rate-limit bucket for the search endpoints.
	BucketSearch = "search"
	// BucketGraphQL is the rate-limit bucket for the GraphQL endpoint.
	BucketGraphQL = "graphql"

	// OutcomeSuccess marks a call that completed with a status below 400 or a
	// gh invocation that exited 0.
	OutcomeSuccess = "success"
	// OutcomeError marks a call that failed, returned status >= 400, or a gh
	// invocation that exited non-zero.
	OutcomeError = "error"

	// ServiceName is the service label value shared by every series this
	// package emits. It is deliberately the agent's own name, not the
	// factory's maintainer-agent-pr-reviewer, so the cross-service query lines
	// up with the watchers.
	ServiceName = "github-pr-review-agent"

	// Rate-limit class values reported on github_api_rate_limited_total. The
	// class is read from the response with the shared bborbe/http classifier;
	// unclassified is the fallback when the response carries no recognizable
	// limit signal.
	rateLimitClassPrimary      = string(libhttp.RateLimitClassPrimary)
	rateLimitClassSecondary    = string(libhttp.RateLimitClassSecondary)
	rateLimitClassUnclassified = string(libhttp.RateLimitClassUnclassified)
)

// githubHosts are the hosts whose HTTP traffic the counting transport
// attributes to GitHub. Requests to any other host (Forgejo, Bitbucket, the
// model router, ...) pass through uncounted.
var githubHosts = map[string]struct{}{
	"api.github.com": {},
	"github.com":     {},
}

// Bucket returns the GitHub rate-limit bucket a request spends, derived from
// the request path only. A response header must never be consulted: the
// bucket a response names belongs to that response and arrives after the
// call, so reading it misattributes every call that follows a different
// bucket's response.
func Bucket(req *http.Request) string {
	if req == nil || req.URL == nil {
		return BucketCore
	}
	path := req.URL.Path
	switch {
	case strings.HasPrefix(path, "/search/"), strings.HasPrefix(path, "/api/v3/search/"):
		return BucketSearch
	case path == "/graphql", path == "/api/graphql":
		return BucketGraphQL
	default:
		return BucketCore
	}
}

// BucketForArgs returns the GitHub rate-limit bucket a gh invocation spends,
// derived from its subcommand arguments only, and whether the invocation is
// counted at all. `gh search …` and `gh api /search/…` are search;
// `gh api graphql` is graphql; every other API subcommand is core. Non-API
// subcommands such as `gh auth setup-git` only touch local git config and
// return counted=false.
func BucketForArgs(args []string) (string, bool) {
	if len(args) == 0 {
		return BucketCore, true
	}
	switch args[0] {
	case "auth":
		return "", false
	case "search":
		return BucketSearch, true
	case "api":
		return bucketForAPIArgs(args[1:]), true
	default:
		return BucketCore, true
	}
}

// bucketForAPIArgs derives the bucket of a `gh api <endpoint>` invocation
// from the endpoint argument.
func bucketForAPIArgs(args []string) string {
	for _, arg := range args {
		switch {
		case strings.HasPrefix(arg, "/search/"), strings.HasPrefix(arg, "search/"):
			return BucketSearch
		case arg == "graphql", arg == "/graphql", strings.HasPrefix(arg, "graphql?"):
			return BucketGraphQL
		}
	}
	return BucketCore
}

// Credential returns the App id as a decimal string, or "anonymous" when the
// id is not positive. It never returns a token, a PEM or an empty string.
func Credential(appID int64) string {
	if appID <= 0 {
		return "anonymous"
	}
	return strconv.FormatInt(appID, 10)
}

// Metrics owns both halves of one mechanism: the counters and the transport
// that feeds them. Installing the transport without the counters, or the
// reverse, is never a valid combination, so they share one interface.
type Metrics interface {
	// IncCall records one counted call in bucket with outcome.
	IncCall(bucket, outcome string)
	// IncRateLimited records one rate-limited response in bucket with class.
	IncRateLimited(bucket, class string)
	// AddCalls adds delta to the call counter for bucket/outcome. A run-once
	// process uses it to carry the value a previous run already pushed, so the
	// pushed series stays cumulative across runs.
	AddCalls(bucket, outcome string, delta float64)
	// AddRateLimited adds delta to the rate-limited counter for bucket/class.
	AddRateLimited(bucket, class string, delta float64)
	// CountingTransport wraps base so every GitHub round trip is counted once.
	CountingTransport(base http.RoundTripper) http.RoundTripper
}

// New registers the counters on registry and returns a usable Metrics. The
// registry is the per-run one the caller pushes; credential is the App id
// string from Credential and cluster is the deployment's cluster label.
func New(registry *prometheus.Registry, credential, cluster string) Metrics {
	m := &metrics{
		credential: credential,
		cluster:    cluster,
		calls: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "github_api_calls_total",
				Help: "Total GitHub API calls, counted once per call at the transport (in-process HTTP round trips) or at the gh exec boundary (gh invocations, not the child process's HTTP round trips), by service, credential, rate-limit bucket, outcome and cluster. The bucket is derived from the request path or the gh subcommand arguments (search, graphql or core), never from a response header; outcome is success for a status below 400 or an exit 0, error otherwise.",
			},
			[]string{"service", "credential", "bucket", "outcome", "cluster"},
		),
		rateLimited: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "github_api_rate_limited_total",
				Help: "Total GitHub API responses rejected by rate limiting, by service, credential, request-path bucket, class and cluster. Counted when the status is 429, or 403 with X-RateLimit-Remaining: 0 or a Retry-After header; class is primary, secondary or unclassified from the shared bborbe/http classifier.",
			},
			[]string{"service", "credential", "bucket", "class", "cluster"},
		),
	}
	registry.MustRegister(m.calls, m.rateLimited)
	m.preinitialise()
	return m
}

type metrics struct {
	credential  string
	cluster     string
	calls       *prometheus.CounterVec
	rateLimited *prometheus.CounterVec
}

// preinitialise materialises every bounded label combination at zero so a
// missing count reads as zero rather than as an absent series.
func (m *metrics) preinitialise() {
	for _, bucket := range []string{BucketCore, BucketSearch, BucketGraphQL} {
		for _, outcome := range []string{OutcomeSuccess, OutcomeError} {
			m.calls.WithLabelValues(ServiceName, m.credential, bucket, outcome, m.cluster).Add(0)
		}
		for _, class := range []string{
			rateLimitClassPrimary,
			rateLimitClassSecondary,
			rateLimitClassUnclassified,
		} {
			m.rateLimited.WithLabelValues(
				ServiceName,
				m.credential,
				bucket,
				class,
				m.cluster,
			).Add(0)
		}
	}
}

// IncCall implements Metrics.
func (m *metrics) IncCall(bucket, outcome string) {
	m.calls.WithLabelValues(ServiceName, m.credential, bucket, outcome, m.cluster).Inc()
}

// IncRateLimited implements Metrics.
func (m *metrics) IncRateLimited(bucket, class string) {
	m.rateLimited.WithLabelValues(ServiceName, m.credential, bucket, class, m.cluster).Inc()
}

// AddCalls implements Metrics.
func (m *metrics) AddCalls(bucket, outcome string, delta float64) {
	m.calls.WithLabelValues(ServiceName, m.credential, bucket, outcome, m.cluster).Add(delta)
}

// AddRateLimited implements Metrics.
func (m *metrics) AddRateLimited(bucket, class string, delta float64) {
	m.rateLimited.WithLabelValues(ServiceName, m.credential, bucket, class, m.cluster).Add(delta)
}

// CountingTransport implements Metrics. Wrapping an already-wrapped transport
// that belongs to the same Metrics returns it unchanged, so the
// http.DefaultTransport wrap and the per-client wraps never double-count the
// same request.
func (m *metrics) CountingTransport(base http.RoundTripper) http.RoundTripper {
	if existing, ok := base.(*countingRoundTripper); ok && existing.metrics == m {
		return base
	}
	return &countingRoundTripper{metrics: m, inner: base}
}

type countingRoundTripper struct {
	metrics Metrics
	inner   http.RoundTripper
}

// RoundTrip calls the inner transport first, then records the call and any
// rate limiting, returning the response and error unchanged. It never reads
// the response body, and a request to a non-GitHub host is not counted.
func (t *countingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.inner.RoundTrip(req)
	if !isGitHubHost(req) {
		return resp, err
	}
	bucket := Bucket(req)
	if err == nil && resp != nil && resp.StatusCode < 400 {
		t.metrics.IncCall(bucket, OutcomeSuccess)
	} else {
		t.metrics.IncCall(bucket, OutcomeError)
	}
	if resp != nil && isRateLimited(resp) {
		t.metrics.IncRateLimited(bucket, rateLimitClass(resp))
	}
	return resp, err
}

// isGitHubHost reports whether the request targets one of the GitHub hosts
// this agent calls. Every other host (Forgejo, Bitbucket, ...) is not
// attributed to GitHub.
func isGitHubHost(req *http.Request) bool {
	if req == nil || req.URL == nil {
		return false
	}
	_, ok := githubHosts[strings.ToLower(req.URL.Hostname())]
	return ok
}

// rateLimitClass classifies resp with the shared GitHub rate-limit rule
// (bborbe/http ClassifyRateLimitResponse). The response body is read into a
// copy and restored so the caller still reads the full body.
func rateLimitClass(resp *http.Response) string {
	switch libhttp.ClassifyRateLimitResponse(resp, readAndRestoreBody(resp)) {
	case libhttp.RateLimitClassPrimary:
		return rateLimitClassPrimary
	case libhttp.RateLimitClassSecondary:
		return rateLimitClassSecondary
	default:
		return rateLimitClassUnclassified
	}
}

// readAndRestoreBody reads resp.Body to EOF and replaces it with a fresh
// reader over the same bytes, so the caller still reads the full body.
func readAndRestoreBody(resp *http.Response) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	return body
}

// isRateLimited reports whether the response is a rate-limit response: a 429,
// or a 403 carrying X-RateLimit-Remaining: 0 or a Retry-After header.
func isRateLimited(resp *http.Response) bool {
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if resp.StatusCode != http.StatusForbidden {
		return false
	}
	return resp.Header.Get("X-RateLimit-Remaining") == "0" ||
		resp.Header.Get("Retry-After") != ""
}

// Noop returns a Metrics that records nothing and leaves transports
// unwrapped. Use it in callers that do not push a registry (local CLI runs).
func Noop() Metrics { return noopMetrics{} }

type noopMetrics struct{}

func (noopMetrics) IncCall(string, string) {}

func (noopMetrics) IncRateLimited(string, string) {}

func (noopMetrics) AddCalls(string, string, float64) {}

func (noopMetrics) AddRateLimited(string, string, float64) {}

func (noopMetrics) CountingTransport(base http.RoundTripper) http.RoundTripper {
	return base
}

// OrNoop returns m when non-nil and Noop otherwise.
func OrNoop(m Metrics) Metrics {
	if m == nil {
		return Noop()
	}
	return m
}
