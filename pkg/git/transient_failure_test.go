// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package git_test

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/bborbe/github-pr-review-agent/pkg/git"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("IsTransientGitError", func() {
	DescribeTable(
		"returns true for transient failures",
		func(err error) {
			Expect(git.IsTransientGitError(err)).To(BeTrue())
		},
		Entry("plain cancellation", context.Canceled),
		Entry("deadline exceeded", context.DeadlineExceeded),
		Entry("wrapped cancellation", fmt.Errorf("git clone: %w", context.Canceled)),
		Entry(
			"dns error",
			&net.DNSError{Err: "no such host", Name: "example.invalid", IsNotFound: true},
		),
		Entry(
			"could not resolve host",
			errors.New(
				"git clone --bare: fatal: unable to access: Could not resolve host: github.com",
			),
		),
		Entry("connection timed out", errors.New("git fetch: Connection timed out")),
		Entry("early eof", errors.New("git fetch: early EOF")),
		Entry(
			"remote end hung up",
			errors.New("git fetch: The remote end hung up unexpectedly"),
		),
		Entry("503 service unavailable", errors.New("git clone --bare: 503 Service Unavailable")),
	)

	DescribeTable(
		"returns false for non-transient failures",
		func(err error) {
			Expect(git.IsTransientGitError(err)).To(BeFalse())
		},
		Entry("not a git repository", errors.New("fatal: not a git repository")),
		Entry("invalid ref", errors.New("invalid ref: -bad")),
		Entry(
			"auth failure",
			errors.New("fatal: could not read Username for 'https://github.com'"),
		),
		Entry("some other error", errors.New("some other error")),
	)

	It("returns false for nil error", func() {
		Expect(git.IsTransientGitError(nil)).To(BeFalse())
	})
})
