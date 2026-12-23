// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	prpkg "github.com/bborbe/github-pr-review-agent/pkg"
)

var _ = Describe("createRunConfig", func() {
	It("sets the dependencies that RunAgent uses without a nil check", func() {
		config := (&application{}).createRunConfig(nil, prpkg.ReviewChunkConfig{})
		Expect(config.CurrentDateTime).NotTo(BeNil())
		Expect(config.AuthSetup).NotTo(BeNil())
	})

	It("passes SkipPost on", func() {
		config := (&application{SkipPost: true}).createRunConfig(nil, prpkg.ReviewChunkConfig{})
		Expect(config.SkipPost).To(BeTrue())
	})
})
