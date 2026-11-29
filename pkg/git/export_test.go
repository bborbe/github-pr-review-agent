// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package git

import (
	"context"
	"time"
)

// CmdEnv exposes the package-private allowlist-env helper for direct testing
// without exec'ing real git subprocesses (which would require an authenticated
// origin and network). Production callers must not depend on this — use
// NewRepoManager and run an actual git operation instead.
func CmdEnv(m RepoManager) []string {
	r, ok := m.(*repoManager)
	if !ok {
		return nil
	}
	return r.cmdEnv()
}

// RunGitWithRetryForTest exposes runGitWithRetry so the retry loop can be
// exercised deterministically (explicit attempt count and delay).
func RunGitWithRetryForTest(
	ctx context.Context,
	label string,
	maxAttempts int,
	baseDelay time.Duration,
	attempt func() error,
) error {
	return runGitWithRetry(ctx, label, maxAttempts, baseDelay, attempt)
}
