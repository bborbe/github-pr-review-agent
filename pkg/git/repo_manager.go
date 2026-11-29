// Copyright (c) 2025 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package git

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

// gitRetryMaxAttempts bounds how many times a transient clone/fetch failure is
// attempted before giving up.
const gitRetryMaxAttempts = 3

// gitRetryBaseDelay is the wait before the first retry; it doubles per attempt.
const gitRetryBaseDelay = 2 * time.Second

// RepoManager manages bare clone caching and per-task worktrees.
//
//counterfeiter:generate -o ../../mocks/repo-manager.go --fake-name RepoManager . RepoManager
type RepoManager interface {
	// EnsureBareClone ensures a bare clone of cloneURL exists and is up to date.
	// Returns the absolute path to the bare repo.
	EnsureBareClone(ctx context.Context, cloneURL string) (string, error)
	// EnsureWorktree ensures a worktree for the given ref and taskID exists.
	// Returns the absolute path to the worktree.
	EnsureWorktree(ctx context.Context, cloneURL, ref, taskID string) (string, error)
	// PruneAllWorktrees runs `git worktree prune` on every bare repo under reposPath.
	PruneAllWorktrees(ctx context.Context) error
}

// NewRepoManager creates a RepoManager backed by the given WorkdirConfig.
//
// ghToken is exported as GH_TOKEN in every git subprocess env so the credential
// helper installed by `gh auth setup-git` (which shells out to `gh auth
// git-credential`) can authenticate HTTPS clones / fetches against private
// repos. Without this, git inherits the pod env (no GH_TOKEN) → `gh auth
// git-credential` returns nothing → clone fails with "authentication required"
// even though the IAT was minted successfully at startup.
//
// The egress proxy variables (HTTP_PROXY, HTTPS_PROXY, NO_PROXY and their
// lowercase forms) are passed through when set, so a sandbox that admits only
// the proxy can still clone with a token.
//
// When ghToken is empty, git subprocesses inherit the parent env unchanged so
// the local-CLI / noop-auth path (using the operator's own gh state) keeps
// working.
func NewRepoManager(cfg WorkdirConfig, ghToken string) RepoManager {
	return &repoManager{cfg: cfg, ghToken: ghToken}
}

type repoManager struct {
	cfg     WorkdirConfig
	ghToken string
}

// cmdEnv returns the allowlisted env for git subprocesses: HOME (for
// ~/.gitconfig), PATH (to resolve git + gh), GH_TOKEN (for the gh credential
// helper), plus any egress proxy variable that is set (HTTP_PROXY, HTTPS_PROXY,
// NO_PROXY and their lowercase forms). Mirrors the env-allowlist hardening in
// githubauth.defaultExecFunc — prevents unrelated pod secrets (DATABASE_URL,
// ANTHROPIC_AUTH_TOKEN, etc.) from leaking into git or any helper it shells out
// to. An unset proxy variable contributes no entry at all.
//
// When ghToken is empty the parent env is returned unchanged so noop paths
// (cmd/run-task with operator's own gh state) keep working.
func (r *repoManager) cmdEnv() []string {
	if r.ghToken == "" {
		return nil
	}
	env := []string{
		"HOME=" + os.Getenv("HOME"),
		"PATH=" + os.Getenv("PATH"),
		"GH_TOKEN=" + r.ghToken,
	}
	for _, key := range []string{
		"HTTP_PROXY",
		"HTTPS_PROXY",
		"NO_PROXY",
		"http_proxy",
		"https_proxy",
		"no_proxy",
	} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

var taskIDRegexp = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
)

func (r *repoManager) EnsureBareClone(ctx context.Context, cloneURL string) (string, error) {
	relPath, err := ParseCloneURL(ctx, cloneURL)
	if err != nil {
		return "", errors.Wrap(ctx, err, "parse clone URL failed")
	}

	barePath := filepath.Join(r.cfg.ReposPath, relPath)

	if _, err := os.Stat(barePath); os.IsNotExist(err) {
		return r.cloneBare(ctx, cloneURL, barePath)
	}

	// Check if the existing directory is a valid bare repo.
	if err := r.runGitCmd(ctx, barePath, "rev-parse", "--git-dir"); err != nil {
		// Half-clone: remove and re-clone.
		if removeErr := os.RemoveAll(barePath); removeErr != nil {
			return "", errors.Wrapf(ctx, removeErr, "remove half-clone %s", barePath)
		}
		return r.cloneBare(ctx, cloneURL, barePath)
	}

	// Valid bare repo: fetch updates.
	if err := r.withRetry(ctx, "fetch", func() error {
		return r.runGitCmd(ctx, barePath, "fetch", "--prune", "origin")
	}); err != nil {
		return "", errors.Wrap(ctx, err, "git fetch failed")
	}

	return barePath, nil
}

func (r *repoManager) cloneBare(ctx context.Context, cloneURL, barePath string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(barePath), 0750); err != nil {
		return "", errors.Wrapf(ctx, err, "create parent dir for %s", barePath)
	}

	if err := r.withRetry(ctx, "clone --bare", func() error {
		// Start each attempt from a clean target: git refuses to clone into a
		// non-empty directory, so a partial first attempt would poison the retry.
		if removeErr := os.RemoveAll(barePath); removeErr != nil {
			return errors.Wrapf(ctx, removeErr, "remove partial clone %s", barePath)
		}
		// #nosec G204 -- cloneURL is validated by ParseCloneURL; barePath is constructed from validated components
		cmd := exec.CommandContext(ctx, "git", "clone", "--bare", cloneURL, barePath)
		var stderr bytes.Buffer
		return r.runCmd(ctx, cmd, &stderr, "clone --bare")
	}); err != nil {
		return "", errors.Wrap(ctx, err, "clone bare repo failed")
	}

	return barePath, nil
}

func (r *repoManager) EnsureWorktree(
	ctx context.Context,
	cloneURL, ref, taskID string,
) (string, error) {
	if !isValidBranchName(ref) {
		return "", errors.Errorf(ctx, "invalid ref: %s", ref)
	}

	if !taskIDRegexp.MatchString(taskID) {
		return "", errors.Errorf(ctx, "invalid task ID (must be UUID): %s", taskID)
	}

	barePath, err := r.EnsureBareClone(ctx, cloneURL)
	if err != nil {
		return "", errors.Wrap(ctx, err, "ensure bare clone failed")
	}

	worktreePath := filepath.Join(r.cfg.WorkPath, taskID)

	if _, err := os.Stat(worktreePath); err == nil {
		return worktreePath, nil
	}

	// #nosec G204 -- barePath constructed from validated URL; worktreePath joined from UUID-validated taskID; ref validated by isValidBranchName
	cmd := exec.CommandContext(ctx, "git", "-C", barePath, "worktree", "add", worktreePath, ref)
	var stderr bytes.Buffer
	if err := r.runCmd(ctx, cmd, &stderr, "worktree add"); err != nil {
		return "", errors.Wrap(ctx, err, "create worktree failed")
	}

	return worktreePath, nil
}

func (r *repoManager) PruneAllWorktrees(ctx context.Context) error {
	if _, err := os.Stat(r.cfg.ReposPath); os.IsNotExist(err) {
		return nil
	}

	return filepath.WalkDir(r.cfg.ReposPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() || !strings.HasSuffix(d.Name(), ".git") {
			return nil
		}

		// #nosec G204 -- path comes from WalkDir over r.cfg.ReposPath (operator-controlled); name ends in ".git" (validated above)
		cmd := exec.CommandContext(ctx, "git", "-C", path, "worktree", "prune")
		cmd.Env = r.cmdEnv()
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if runErr := cmd.Run(); runErr != nil {
			glog.Warningf(
				"git worktree prune in %s failed: %s",
				path,
				strings.TrimSpace(stderr.String()),
			)
		}

		return filepath.SkipDir
	})
}

func (r *repoManager) runGitCmd(ctx context.Context, repoPath string, args ...string) error {
	// #nosec G204 -- repoPath is from validated bare clone path; args are hardcoded git subcommands
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repoPath}, args...)...)
	var stderr bytes.Buffer
	return r.runCmd(ctx, cmd, &stderr, args[0])
}

// runCmd runs cmd with the allowlisted git env, capturing stderr, and wraps a
// failure with the underlying exec error — or the context cause when the
// context is done — so errors.Is(err, context.Canceled/DeadlineExceeded)
// works through the returned chain. label names the git subcommand.
func (r *repoManager) runCmd(
	ctx context.Context,
	cmd *exec.Cmd,
	stderr *bytes.Buffer,
	label string,
) error {
	cmd.Env = r.cmdEnv()
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		cause := err
		if ctxErr := ctx.Err(); ctxErr != nil {
			cause = ctxErr
		}
		return errors.Wrapf(ctx, cause, "git %s: %s", label, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// runGitWithRetry runs attempt up to maxAttempts times. It retries only when
// the attempt error is transient (IsTransientGitError) AND the context is
// still live; between attempts it waits baseDelay * 2^(attempt-1), selecting
// on ctx.Done() so a cancellation aborts the wait immediately. It returns the
// last error (nil on success).
func runGitWithRetry(
	ctx context.Context,
	label string,
	maxAttempts int,
	baseDelay time.Duration,
	attempt func() error,
) error {
	var lastErr error
	for attemptIndex := 1; attemptIndex <= maxAttempts; attemptIndex++ {
		lastErr = attempt()
		if lastErr == nil {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if !IsTransientGitError(lastErr) {
			return lastErr
		}
		if attemptIndex == maxAttempts {
			return lastErr
		}
		delay := baseDelay << (attemptIndex - 1)
		glog.V(2).Infof(
			"git %s attempt %d/%d failed, retrying in %s: %v",
			label,
			attemptIndex,
			maxAttempts,
			delay,
			lastErr,
		)
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(delay):
		}
	}
	return lastErr
}

// withRetry runs attempt through runGitWithRetry with the package retry budget.
func (r *repoManager) withRetry(
	ctx context.Context,
	label string,
	attempt func() error,
) error {
	return runGitWithRetry(ctx, label, gitRetryMaxAttempts, gitRetryBaseDelay, attempt)
}
