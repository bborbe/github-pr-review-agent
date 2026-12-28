// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	pkg "github.com/bborbe/github-pr-review-agent/pkg"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("NewReviewIgnoreMatcher", func() {
	DescribeTable(
		"matching",
		func(content string, path string, wantMatch bool, wantEmpty bool) {
			matcher := pkg.NewReviewIgnoreMatcher([]byte(content))
			Expect(matcher.Match(path)).To(Equal(wantMatch))
			Expect(matcher.Empty()).To(Equal(wantEmpty))
		},
		Entry("empty content excludes nothing", "", "vendor/x.go", false, true),
		Entry("comment-only content excludes nothing", "# comment\n\n", "vendor/x.go", false, true),
		Entry(
			"directory pattern matches a nested path",
			"vendor/\n",
			"vendor/github.com/x/y.go",
			true,
			false,
		),
		Entry("directory pattern leaves a non-matching path", "vendor/\n", "main.go", false, false),
		Entry("file pattern matches a root path", "CHANGELOG.md\n", "CHANGELOG.md", true, false),
		Entry(
			"file pattern matches at any depth",
			"CHANGELOG.md\n",
			"docs/CHANGELOG.md",
			true,
			false,
		),
		Entry("never matches .reviewignore itself", "*\n", ".reviewignore", false, false),
		Entry(
			"an excluded parent directory is not re-included",
			"generated/\n!generated/README.md\n",
			"generated/README.md",
			true,
			false,
		),
		Entry(
			"CRLF line endings still match",
			"vendor/\r\nCHANGELOG.md\r\n",
			"vendor/x.go",
			true,
			false,
		),
		Entry(
			"CRLF comment-only content excludes nothing",
			"# comment\r\n",
			"vendor/x.go",
			false,
			true,
		),
		Entry(
			"a negation re-includes a file under a non-excluded parent",
			"*.log\n!keep.log\n",
			"keep.log",
			false,
			false,
		),
		Entry(
			"a trailing-space pattern still matches",
			"vendor/   \n",
			"vendor/x.go",
			true,
			false,
		),
	)
})
