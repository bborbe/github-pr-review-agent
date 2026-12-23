// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubauth

import (
	"context"

	"github.com/bborbe/github-pr-review-agent/pkg/github"
)

// NewGhAuthSetupGitWithExecFunc exposes the test-only constructor for
// injecting a fake exec function. Keeping the adapter in a _test file keeps
// the production file free of any direct gh exec call: every production
// invocation goes through the github.GhExec chokepoint.
var NewGhAuthSetupGitWithExecFunc = newGhAuthSetupGitWithExecFunc

// NewGhAuthSetupGitWithExecFuncAdapter adapts the legacy exec-function shape
// to the github.GhExec chokepoint interface.
func newGhAuthSetupGitWithExecFunc(
	ghToken string,
	execFunc func(ctx context.Context, name string, args ...string) ([]byte, error),
) Configurator {
	return newGhAuthSetupGitWithExec(ghToken, execFuncAdapter{execFunc: execFunc})
}

type execFuncAdapter struct {
	execFunc func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func (a execFuncAdapter) Run(
	ctx context.Context,
	_ github.GhOptions,
	args ...string,
) ([]byte, []byte, error) {
	out, err := a.execFunc(ctx, "gh", args...)
	return out, nil, err
}
