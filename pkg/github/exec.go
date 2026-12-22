// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package github

import (
	"bytes"
	"context"
	"os"
	"os/exec"

	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
)

// ghBinary is the GitHub CLI binary every counted invocation runs.
const ghBinary = "gh"

// GhOptions configures one gh CLI invocation.
type GhOptions struct {
	// Token, when non-empty, is exported to the subprocess as GH_TOKEN.
	Token string
	// MinimalEnv restricts the subprocess environment to HOME, PATH and
	// GH_TOKEN. Used by `gh auth setup-git`, which shells out to git.
	MinimalEnv bool
	// Combined merges stdout and stderr into one stream returned as stdout.
	Combined bool
}

// GhExec runs gh CLI subcommands through one counting chokepoint, so every
// gh invocation in the process is attributed on the github_api_* counters.
// A nil Metrics disables counting.
type GhExec interface {
	Run(
		ctx context.Context,
		opts GhOptions,
		args ...string,
	) (stdout, stderr []byte, err error)
}

// NewGhExec returns the production gh chokepoint. apiMetrics may be nil
// (counting disabled) for tools that do not push a registry.
func NewGhExec(apiMetrics githubapimetrics.Metrics) GhExec {
	return &ghExec{apiMetrics: apiMetrics, command: runGhCommand}
}

type ghExec struct {
	apiMetrics githubapimetrics.Metrics
	command    func(ctx context.Context, opts GhOptions, args []string) ([]byte, []byte, error)
}

// Run executes one gh invocation and records it on the counters. The
// invocation is counted whether it succeeds or fails: outcome is success for
// an exit 0 and error otherwise.
func (e *ghExec) Run(
	ctx context.Context,
	opts GhOptions,
	args ...string,
) ([]byte, []byte, error) {
	stdout, stderr, err := e.command(ctx, opts, args)
	e.record(args, err)
	return stdout, stderr, err
}

// record counts one invocation by the bucket its arguments name and the
// outcome its exit status produced. Non-API subcommands (auth setup-git) are
// not counted.
func (e *ghExec) record(args []string, err error) {
	if e.apiMetrics == nil {
		return
	}
	bucket, counted := githubapimetrics.BucketForArgs(args)
	if !counted {
		return
	}
	outcome := githubapimetrics.OutcomeSuccess
	if err != nil {
		outcome = githubapimetrics.OutcomeError
	}
	e.apiMetrics.IncCall(bucket, outcome)
}

func runGhCommand(ctx context.Context, opts GhOptions, args []string) ([]byte, []byte, error) {
	return runExecCommand(ctx, ghBinary, opts, args)
}

// runExecCommand runs one command with the env and output rules of the gh
// chokepoint: GH_TOKEN exported when a token is set, the minimal env when
// requested, and combined output when requested.
func runExecCommand(
	ctx context.Context,
	name string,
	opts GhOptions,
	args []string,
) ([]byte, []byte, error) {
	// #nosec G204 -- binary is the hardcoded gh CLI; args are built by callers from validated input
	cmd := exec.CommandContext(ctx, name, args...)
	switch {
	case opts.MinimalEnv && opts.Token != "":
		cmd.Env = []string{
			"HOME=" + os.Getenv("HOME"),
			"PATH=" + os.Getenv("PATH"),
			"GH_TOKEN=" + opts.Token,
		}
	case opts.Token != "":
		cmd.Env = append(os.Environ(), "GH_TOKEN="+opts.Token)
	}
	if opts.Combined {
		out, err := cmd.CombinedOutput()
		return out, nil, err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}
