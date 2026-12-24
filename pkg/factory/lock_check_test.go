// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package factory_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	prpkg "github.com/bborbe/github-pr-review-agent/pkg"
	"github.com/bborbe/github-pr-review-agent/pkg/factory"
	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/maintainer/prurl"
)

// lockFactoryTransport stubs api.github.com calls and delegates everything else
// (including the httptest lock check server) to the wrapped transport.
type lockFactoryTransport struct {
	base     http.RoundTripper
	mu       sync.Mutex
	requests []*http.Request
}

func (t *lockFactoryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.github.com" {
		return t.base.RoundTrip(req)
	}
	t.mu.Lock()
	t.requests = append(t.requests, req)
	t.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusCreated,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"id":1}`)),
		Request:    req,
	}, nil
}

func (t *lockFactoryTransport) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.requests)
}

func newFactoryLockServer(
	lockID string,
	validUntil time.Time,
) (*httptest.Server, func() int) {
	var mu sync.Mutex
	count := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		count++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(
			w,
			`{"lock_id":%q,"lock_valid_until":%q}`,
			lockID,
			validUntil.UTC().Format(time.RFC3339),
		)
	}))
	return server, func() int {
		mu.Lock()
		defer mu.Unlock()
		return count
	}
}

var _ = Describe("Lock check factory wiring", func() {
	var (
		ctx    context.Context
		stub   *lockFactoryTransport
		prInfo prurl.PRInfo
		origin http.RoundTripper
	)

	BeforeEach(func() {
		ctx = context.Background()
		prInfo = prurl.PRInfo{Owner: "bborbe", Repo: "maintainer", Number: 2}
		origin = http.DefaultTransport
		stub = &lockFactoryTransport{base: origin}
		http.DefaultTransport = stub
		DeferCleanup(func() { http.DefaultTransport = origin })
	})

	It("makes no Lock check request when the config is disabled", func() {
		server, count := newFactoryLockServer("lock-own", time.Now().UTC().Add(time.Hour))
		DeferCleanup(server.Close)

		poster := factory.CreatePrPoster(
			"tok",
			"bot",
			libtime.NewCurrentDateTime(),
			nil,
			prpkg.LockCheckConfig{},
		)

		result := poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run")

		Expect(result.Outcome).To(Equal("success"))
		Expect(count()).To(Equal(0))
		Expect(stub.count()).To(Equal(1))
	})

	It("runs the Lock check when enabled and gates on a mismatch", func() {
		server, count := newFactoryLockServer("lock-other", time.Now().UTC().Add(time.Hour))
		DeferCleanup(server.Close)
		cfg := prpkg.LockCheckConfig{
			URL:     server.URL,
			LockID:  "lock-own",
			Secret:  "lock-secret",
			Timeout: libtime.Duration(15 * time.Second),
			Now:     libtime.NewCurrentDateTime(),
		}

		poster := factory.CreatePrPoster(
			"tok",
			"bot",
			libtime.NewCurrentDateTime(),
			nil,
			cfg,
		)

		result := poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run")

		Expect(result.Outcome).To(Equal("failed"))
		Expect(result.FailureStep).To(Equal("lock_check"))
		Expect(result.ErrorMessage).To(HavePrefix("lock_check_lost: lock_id_mismatch"))
		Expect(count()).To(Equal(1))
		Expect(stub.count()).To(Equal(0))
	})

	It("runs the Lock check when enabled and delegates on a passing answer", func() {
		server, count := newFactoryLockServer("lock-own", time.Now().UTC().Add(time.Hour))
		DeferCleanup(server.Close)
		cfg := prpkg.LockCheckConfig{
			URL:     server.URL,
			LockID:  "lock-own",
			Secret:  "lock-secret",
			Timeout: libtime.Duration(15 * time.Second),
			Now:     libtime.NewCurrentDateTime(),
		}

		poster := factory.CreatePrPoster(
			"tok",
			"bot",
			libtime.NewCurrentDateTime(),
			nil,
			cfg,
		)

		result := poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run")

		Expect(result.Outcome).To(Equal("success"))
		Expect(count()).To(Equal(1))
		Expect(stub.count()).To(Equal(1))
	})

	It("passes the Lock config through ResolvePosters", func() {
		server, count := newFactoryLockServer("lock-other", time.Now().UTC().Add(time.Hour))
		DeferCleanup(server.Close)
		cfg := prpkg.LockCheckConfig{
			URL:     server.URL,
			LockID:  "lock-own",
			Secret:  "lock-secret",
			Timeout: libtime.Duration(15 * time.Second),
			Now:     libtime.NewCurrentDateTime(),
		}

		poster, verifier := factory.ResolvePosters(factory.RunConfig{
			GHToken:         "tok",
			CurrentDateTime: libtime.NewCurrentDateTime(),
			LockCheck:       cfg,
		}, "bot")

		Expect(verifier).NotTo(BeNil())
		result := poster.PostFailureMarker(ctx, prInfo, "sha", "post_failed", "reason", "run")

		Expect(result.Outcome).To(Equal("failed"))
		Expect(result.FailureStep).To(Equal("lock_check"))
		Expect(result.ErrorMessage).To(HavePrefix("lock_check_lost: lock_id_mismatch"))
		Expect(count()).To(Equal(1))
		Expect(stub.count()).To(Equal(0))
	})
})
