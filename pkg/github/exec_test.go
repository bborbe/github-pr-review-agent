// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package github_test

import (
	"context"
	stderrors "errors"
	"strings"

	prpkg "github.com/bborbe/github-pr-review-agent/pkg"
	"github.com/bborbe/github-pr-review-agent/pkg/github"
	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
	"github.com/bborbe/github-pr-review-agent/pkg/githubauth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

const (
	execTestCredential = "3798945"
	execTestCluster    = "nuke-prod"
)

func execCounterValue(
	registry *prometheus.Registry,
	name string,
	want map[string]string,
) (float64, bool) {
	families, err := registry.Gather()
	Expect(err).NotTo(HaveOccurred())
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			if execLabelsMatch(metric.GetLabel(), want) {
				return metric.GetCounter().GetValue(), true
			}
		}
	}
	return 0, false
}

func execLabelsMatch(pairs []*dto.LabelPair, want map[string]string) bool {
	if len(pairs) != len(want) {
		return false
	}
	for _, pair := range pairs {
		if want[pair.GetName()] != pair.GetValue() {
			return false
		}
	}
	return true
}

func execCallsValue(registry *prometheus.Registry, bucket, outcome string) float64 {
	value, _ := execCounterValue(registry, "github_api_calls_total", map[string]string{
		"service":    githubapimetrics.ServiceName,
		"credential": execTestCredential,
		"bucket":     bucket,
		"outcome":    outcome,
		"cluster":    execTestCluster,
	})
	return value
}

var _ = Describe("GhExec environment", func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	It("returns nil error and empty output when the command succeeds", func() {
		stdout, stderr, err := github.RunExecCommandForTest(
			ctx, "true", github.GhOptions{}, nil,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(BeEmpty())
	})

	It("returns an error and captured output when the command fails", func() {
		_, _, err := github.RunExecCommandForTest(ctx, "false", github.GhOptions{}, nil)
		Expect(err).To(HaveOccurred())
	})

	It("exports GH_TOKEN into the subprocess env when token is non-empty", func() {
		// Mirrors the prod failure mode: without GH_TOKEN exported into the
		// gh subprocess env, `gh auth setup-git` exits with
		// "You are not logged into any GitHub hosts" even though the IAT was
		// minted successfully. Use `sh -c 'echo $GH_TOKEN'` as a portable
		// probe — exec inherits PATH and `sh` exists on Linux + macOS.
		// Hyphen-after-prefix breaks the real-IAT regex so secret scanners do
		// not false-positive on this literal.
		const token = "ghs-TEST-TOKEN-NOT-A-REAL-IAT" //nolint:gosec // test literal echoed by sh probe, not a real credential
		stdout, _, err := github.RunExecCommandForTest(
			ctx,
			"sh",
			github.GhOptions{Token: token, MinimalEnv: true},
			[]string{"-c", "echo $GH_TOKEN"},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(string(stdout))).To(Equal(token))
	})

	It(
		"does not export GH_TOKEN when token is empty so the subprocess inherits the parent env unchanged",
		func() {
			stdout, _, err := github.RunExecCommandForTest(
				ctx,
				"sh",
				github.GhOptions{},
				[]string{"-c", "env | grep -c '^GH_TOKEN=$' || true"},
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.TrimSpace(string(stdout))).To(Equal("0"))
		},
	)

	It("merges stdout and stderr when Combined is set", func() {
		stdout, stderr, err := github.RunExecCommandForTest(
			ctx,
			"sh",
			github.GhOptions{Combined: true},
			[]string{"-c", "echo out; echo err >&2"},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(stdout)).To(ContainSubstring("out"))
		Expect(string(stdout)).To(ContainSubstring("err"))
		Expect(stderr).To(BeEmpty())
	})
})

var _ = Describe("GhExec counting", func() {
	var (
		ctx        context.Context
		registry   *prometheus.Registry
		apiMetrics githubapimetrics.Metrics
		recorded   [][]string
	)

	BeforeEach(func() {
		ctx = context.Background()
		registry = prometheus.NewRegistry()
		apiMetrics = githubapimetrics.New(registry, execTestCredential, execTestCluster)
		recorded = nil
	})

	It("counts a successful invocation as core success", func() {
		exec := github.NewGhExecWithCommandForTest(
			apiMetrics,
			func(_ context.Context, _ github.GhOptions, args []string) ([]byte, []byte, error) {
				recorded = append(recorded, args)
				return nil, nil, nil
			},
		)
		_, _, err := exec.Run(ctx, github.GhOptions{}, "pr", "view", "1")
		Expect(err).NotTo(HaveOccurred())
		Expect(execCallsValue(registry, "core", "success")).To(Equal(float64(1)))
		Expect(recorded).To(Equal([][]string{{"pr", "view", "1"}}))
	})

	It("counts a failing invocation as core error", func() {
		exec := github.NewGhExecWithCommandForTest(
			apiMetrics,
			func(_ context.Context, _ github.GhOptions, _ []string) ([]byte, []byte, error) {
				return nil, nil, stderrors.New("exit status 1")
			},
		)
		_, _, err := exec.Run(ctx, github.GhOptions{}, "pr", "view", "1")
		Expect(err).To(HaveOccurred())
		Expect(execCallsValue(registry, "core", "error")).To(Equal(float64(1)))
	})

	It("does not count auth setup-git", func() {
		exec := github.NewGhExecWithCommandForTest(
			apiMetrics,
			func(_ context.Context, _ github.GhOptions, _ []string) ([]byte, []byte, error) {
				return nil, nil, nil
			},
		)
		_, _, err := exec.Run(ctx, github.GhOptions{}, "auth", "setup-git")
		Expect(err).NotTo(HaveOccurred())
		for _, outcome := range []string{"success", "error"} {
			Expect(execCallsValue(registry, "core", outcome)).To(Equal(float64(0)))
		}
	})
})

var _ = Describe("Client chokepoint coverage", func() {
	var (
		ctx        context.Context
		registry   *prometheus.Registry
		apiMetrics githubapimetrics.Metrics
		recorded   [][]string
		exec       github.GhExec
	)

	BeforeEach(func() {
		ctx = context.Background()
		registry = prometheus.NewRegistry()
		apiMetrics = githubapimetrics.New(registry, execTestCredential, execTestCluster)
		recorded = nil
		exec = github.NewGhExecWithCommandForTest(
			apiMetrics,
			func(_ context.Context, _ github.GhOptions, args []string) ([]byte, []byte, error) {
				recorded = append(recorded, args)
				switch {
				case len(args) >= 3 && args[0] == "pr" && args[1] == "view" &&
					strings.Contains(strings.Join(args, " "), "state,mergedAt,headRefOid"):
					return []byte(`{"state":"OPEN","mergedAt":"","headRefOid":"sha"}`), nil, nil
				case len(args) >= 2 && args[0] == "pr" && args[1] == "view":
					return []byte("head\nbase\n"), nil, nil
				case len(args) >= 2 && args[0] == "pr" && args[1] == "diff":
					return []byte("diff --git a/x b/x"), nil, nil
				default:
					return nil, nil, nil
				}
			},
		)
	})

	It("routes all six client methods and Setup through the chokepoint", func() {
		client := github.NewGHClient("test-token", exec)

		_, err := client.GetPRBranches(ctx, "o", "r", 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(client.PostComment(ctx, "o", "r", 1, "body")).To(Succeed())
		_, _, _, err = client.PRState(ctx, "https://github.com/o/r/pull/1")
		Expect(err).NotTo(HaveOccurred())
		_, err = client.PRDiff(ctx, "https://github.com/o/r/pull/1")
		Expect(err).NotTo(HaveOccurred())
		Expect(
			client.NotifySuperseded(ctx, "https://github.com/o/r/pull/1", "ref", "sha", "run"),
		).To(Succeed())
		Expect(client.SubmitReview(ctx, "o", "r", 1, "body", prpkg.VerdictApprove)).To(Succeed())

		Expect(execCallsValue(registry, "core", "success")).To(Equal(float64(6)))

		// Setup goes through the same chokepoint; auth setup-git is excluded.
		setup := githubauth.NewGhAuthSetupGit("test-token", exec)
		Expect(setup.Setup(ctx)).To(Succeed())
		Expect(execCallsValue(registry, "core", "success")).To(Equal(float64(6)))

		subcommands := make([]string, 0, len(recorded))
		for _, args := range recorded {
			subcommands = append(subcommands, strings.Join(args[:min(2, len(args))], " "))
		}
		Expect(subcommands).To(ContainElements(
			"pr view", "pr comment", "pr diff", "pr review", "auth setup-git",
		))
	})

	It("counts a failing client call as error outcome", func() {
		failing := github.NewGhExecWithCommandForTest(
			apiMetrics,
			func(_ context.Context, _ github.GhOptions, _ []string) ([]byte, []byte, error) {
				return nil, []byte("boom"), stderrors.New("exit status 1")
			},
		)
		client := github.NewGHClient("test-token", failing)
		_, err := client.GetPRBranches(ctx, "o", "r", 1)
		Expect(err).To(HaveOccurred())
		Expect(execCallsValue(registry, "core", "error")).To(Equal(float64(1)))
	})
})
