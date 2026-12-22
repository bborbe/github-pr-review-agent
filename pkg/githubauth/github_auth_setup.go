// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubauth

import (
	"context"
	stderrors "errors"
	"strings"

	"github.com/bborbe/errors"
	"github.com/bborbe/github-pr-review-agent/pkg/github"
	"github.com/golang/glog"
)

// maxCapturedOutputBytes bounds the captured gh stdout+stderr included in the
// wrapped error to avoid runaway error bodies if gh ever spews large output.
const maxCapturedOutputBytes = 4096

// Configurator configures git credential helpers for GitHub at pod startup.
// The pod implementation invokes `gh auth setup-git`; the local-CLI noop
// returns nil without touching any config file.
//
//counterfeiter:generate -o ../../mocks/github-auth-setup.go --fake-name GitHubAuthSetup . Configurator
type Configurator interface {
	Setup(ctx context.Context) error
}

// NewGhAuthSetupGit returns a Configurator that invokes `gh auth setup-git`
// when ghToken is non-empty. When ghToken is empty the Setup call is a no-op
// so pods that target non-GitHub hosts start cleanly without a token.
//
// The token is bound into the exec chokepoint here so the gh subprocess
// receives GH_TOKEN in its env — without that, gh inherits the pod env
// (which has no token under GitHub App auth) and dies with "You are not
// logged into any GitHub hosts" even though the IAT was minted successfully.
// Every invocation runs through exec, the counting chokepoint, so
// `gh auth setup-git` (a non-API subcommand) is excluded from the counters.
func NewGhAuthSetupGit(ghToken string, exec github.GhExec) Configurator {
	return &ghAuthSetupGit{ghToken: ghToken, exec: exec}
}

// ghAuthSetupGit is the real implementation; exec is the gh chokepoint.
type ghAuthSetupGit struct {
	ghToken string
	exec    github.GhExec
}

func (g *ghAuthSetupGit) Setup(ctx context.Context) error {
	if g.ghToken == "" {
		glog.V(2).Infof("github-auth-setup: GH_TOKEN not set, skipping gh auth setup-git")
		return nil
	}
	glog.V(2).Infof("github-auth-setup: running gh auth setup-git")
	// The subprocess receives a minimal allowlisted env (HOME, PATH,
	// GH_TOKEN): gh needs HOME to locate ~/.config/gh and PATH to resolve
	// `git` for `gh auth setup-git`, and restricting the env prevents other
	// pod secrets from leaking into the gh subprocess or anything gh shells
	// out to. Output is combined so the caller can scrub secrets out of it.
	out, _, err := g.exec.Run(ctx, github.GhOptions{
		Token:      g.ghToken,
		MinimalEnv: true,
		Combined:   true,
	}, "auth", "setup-git")
	if err != nil {
		// Scrub the literal token from both the captured output and the wrapped
		// underlying error message: gh's stdout/stderr (and exec wrappers that
		// echo arguments) may embed the token. Bounded tail keeps error bodies
		// sane even if gh ever produces large output.
		captured := truncateTail(scrubToken(string(out), g.ghToken), maxCapturedOutputBytes)
		sanitizedErr := stderrors.New(scrubToken(err.Error(), g.ghToken))
		glog.V(4).Infof("github-auth-setup: gh auth setup-git failed: %s", captured)
		if captured == "" {
			return errors.Wrapf(ctx, sanitizedErr, "gh auth setup-git failed")
		}
		return errors.Wrapf(ctx, sanitizedErr, "gh auth setup-git failed: %s", captured)
	}
	glog.V(2).Infof("github-auth-setup: gh auth setup-git complete")
	return nil
}

// scrubToken removes every occurrence of token from s. When token is empty the
// string is returned unchanged so the helper is safe to call unconditionally.
func scrubToken(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "***")
}

// truncateTail returns the last maxBytes bytes of s. When s is within the
// limit it is returned unchanged; an oversized prefix is replaced with a
// "...[truncated]" marker so operators reading the error know output was clipped.
func truncateTail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return "...[truncated]" + s[len(s)-maxBytes:]
}

// NewNoopAuthSetup returns a Configurator that always returns nil.
// Used by cmd/run-task so the developer's existing gh auth login continues
// to handle credentials; ~/.gitconfig is never mutated by the agent.
func NewNoopAuthSetup() Configurator {
	return &noopAuthSetup{}
}

type noopAuthSetup struct{}

func (n *noopAuthSetup) Setup(_ context.Context) error { return nil }

// newGhAuthSetupGitWithExec constructs a GhAuthSetupGit with an injected gh
// chokepoint for testing. Exposed to external _test packages via
// export_test.go; kept unexported here so production callers cannot bypass
// the production exec chokepoint.
func newGhAuthSetupGitWithExec(ghToken string, exec github.GhExec) Configurator {
	return &ghAuthSetupGit{ghToken: ghToken, exec: exec}
}
