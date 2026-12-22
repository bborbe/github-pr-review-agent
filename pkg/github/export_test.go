// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package github

import (
	"context"

	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
)

// BuildSupersededNoticeBodyForTest exposes buildSupersededNoticeBody so the
// table tests in github_test can assert the bounded body contract without
// exposing it to production callers.
func BuildSupersededNoticeBodyForTest(ref, headRefOid, runID string) string {
	return buildSupersededNoticeBody(ref, headRefOid, runID)
}

// NewGhExecWithCommandForTest builds the production chokepoint with an
// injected command function, so tests can drive counted invocations without
// running the gh binary.
func NewGhExecWithCommandForTest(
	apiMetrics githubapimetrics.Metrics,
	command func(ctx context.Context, opts GhOptions, args []string) ([]byte, []byte, error),
) GhExec {
	return &ghExec{apiMetrics: apiMetrics, command: command}
}

// RunExecCommandForTest runs the production exec env logic against an
// arbitrary binary so tests can probe the subprocess environment.
var RunExecCommandForTest = runExecCommand
