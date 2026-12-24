// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package prompts_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	claudelib "github.com/bborbe/agent/claude"
	"github.com/bborbe/github-pr-review-agent/pkg/prompts"
	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const sampleFindings = `{"stats":{"yamls_run":66,"findings_count":1,"elapsed_ms":10},` +
	`"findings_by_owner":{"go-error-assistant":[{"rule_id":"go-errors/no-fmt-errorf"}]},"errors":[]}`

var _ = Describe("BuildExecutionInstructions", func() {
	var (
		ctx        context.Context
		tmpDir     string
		cmdDir     string
		fakePlugin string
	)

	fakePlugin = "---\ndescription: Test plugin\nallowed-tools: Task\n---\n# PR Review\n\nProcedure body line 1.\nProcedure body line 2.\n"

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		tmpDir, err = os.MkdirTemp("", "prompts-test-*")
		Expect(err).NotTo(HaveOccurred())

		cmdDir = filepath.Join(tmpDir, "plugins", "marketplaces", "coding", "commands")
		Expect(os.MkdirAll(cmdDir, 0750)).To(Succeed())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
	})

	writePlugin := func(content string) {
		Expect(
			os.WriteFile(filepath.Join(cmdDir, "pr-review.md"), []byte(content), 0600),
		).To(Succeed())
	}

	Describe("happy path", func() {
		It("returns two instructions with correct content", func() {
			writePlugin(fakePlugin)

			instructions, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"standard",
				"main",
				true,
				sampleFindings,
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(instructions).To(HaveLen(2))
			Expect(instructions[0].Name).To(Equal("workflow"))
			Expect(instructions[1].Name).To(Equal("output-format"))

			workflow := instructions[0].Content
			Expect(workflow).To(ContainSubstring("TARGET_BRANCH**: main"))
			Expect(workflow).To(ContainSubstring("mode**: standard"))
			Expect(workflow).To(ContainSubstring("Procedure body line 1."))
			Expect(workflow).NotTo(ContainSubstring("description: Test plugin"))
			Expect(workflow).To(ContainSubstring("Final step — emit verdict JSON"))
			Expect(workflow).To(ContainSubstring("blocking"))
			Expect(workflow).To(ContainSubstring("blocking_reason"))
			Expect(workflow).To(ContainSubstring("Verdict roll-up"))
		})
	})

	Describe("worktree cwd guidance", func() {
		It(
			"tells the model its cwd is the worktree and to use plain git, never `git -C <path>`",
			func() {
				writePlugin(fakePlugin)

				instructions, err := prompts.BuildExecutionInstructions(
					ctx,
					claudelib.ClaudeConfigDir(tmpDir),
					"standard",
					"main",
					true,
					sampleFindings,
					"",
					libtime.Duration(25*time.Minute),
				)
				Expect(err).NotTo(HaveOccurred())

				workflow := instructions[0].Content
				Expect(workflow).To(ContainSubstring("Working directory"))
				Expect(workflow).To(ContainSubstring("never `git -C <path>`"))
			},
		)
	})

	// The review phase is round-trip bound: measured on the sun capture
	// 2026-11-20, tool execution is 1 s of a 211 s review while 99.5 % is model
	// wait, and 63 % of round trips issue exactly one call. Both statements the
	// header carries to cut that are pinned here so a later refactor cannot drop
	// them silently.
	Describe("round-trip budget", func() {
		build := func() string {
			writePlugin(fakePlugin)
			instructions, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"short",
				"main",
				true,
				sampleFindings,
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).NotTo(HaveOccurred())
			return instructions[0].Content
		}

		It("states the checkout is already verified and forbids re-checking it", func() {
			workflow := build()
			Expect(workflow).To(ContainSubstring("Environment — already verified, do not re-check"))
			Expect(workflow).To(ContainSubstring("ALREADY_AT_HEAD"))
			Expect(workflow).To(ContainSubstring("do NOT create, remove or switch a worktree"))
			Expect(workflow).To(ContainSubstring("start at Step 0c"))
		})

		It("tells the model to batch independent tool calls into one message", func() {
			workflow := build()
			Expect(workflow).To(ContainSubstring("Round trips are the budget"))
			Expect(workflow).To(ContainSubstring("MULTIPLE tool calls in the SAME message"))
			// Batching must never be offered for dependent calls: a wrong call
			// costs more than the wait it saves.
			Expect(workflow).To(ContainSubstring("do not depend on each other's output"))
		})

		It("places both statements before the inlined procedure body", func() {
			workflow := build()
			procedure := strings.Index(workflow, "Procedure body line 1.")
			Expect(
				strings.Index(workflow, "Environment — already verified"),
			).To(BeNumerically("<", procedure))
			Expect(
				strings.Index(workflow, "Round trips are the budget"),
			).To(BeNumerically("<", procedure))
		})
	})

	Describe("funnel injected (agent ran the funnel)", func() {
		It("injects the findings JSON and forbids re-running the runner", func() {
			writePlugin(fakePlugin)

			instructions, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"selector",
				"main",
				true,
				sampleFindings,
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).NotTo(HaveOccurred())

			workflow := instructions[0].Content
			pluginRoot := filepath.Join(tmpDir, "plugins", "marketplaces", "coding")
			// Authoritative funnel JSON is embedded for the model to consume.
			Expect(workflow).To(ContainSubstring("ALREADY RUN"))
			Expect(workflow).To(ContainSubstring("go-errors/no-fmt-errorf"))
			// The funnel is over-inclusive by design: the model must verify each
			// finding against the actual file before reporting it, and must NOT be
			// told to treat findings as pre-confirmed (regression guard for the
			// github-pr-reviewer false-positive incident, 2026-08-19).
			Expect(workflow).To(ContainSubstring("OVER-INCLUSIVE"))
			Expect(workflow).To(ContainSubstring("VERIFY EACH FINDING"))
			Expect(workflow).NotTo(ContainSubstring("confirmed MUST-tier"))
			Expect(workflow).NotTo(ContainSubstring("do NOT re-derive, re-run, or second-guess"))
			// Guide read by literal path (Read tool), probe skipped.
			Expect(workflow).To(ContainSubstring(pluginRoot + "/docs/selector-mode-guide.md"))
			// The model must NOT be told to run the runner or redirect to a temp file
			// (the old prescribed form the allowlist could never match).
			Expect(workflow).NotTo(ContainSubstring("> /tmp/pr-review-findings.json"))
			Expect(workflow).NotTo(ContainSubstring("run exactly"))
			// Steer lands before the inlined procedure body.
			Expect(strings.Index(workflow, "Pre-computed mechanical funnel")).
				To(BeNumerically("<", strings.Index(workflow, "Procedure body line 1.")))
		})
	})

	Describe("funnel failed (agent could not run the funnel)", func() {
		It("injects a fail-closed status and forbids a silent approve", func() {
			writePlugin(fakePlugin)

			instructions, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"selector",
				"main",
				false,
				"",
				"ast-grep runner script not found",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).NotTo(HaveOccurred())

			workflow := instructions[0].Content
			Expect(workflow).To(ContainSubstring("COULD NOT RUN"))
			Expect(workflow).To(ContainSubstring("ast-grep runner script not found"))
			Expect(workflow).To(ContainSubstring("request-changes"))
			Expect(workflow).To(ContainSubstring("UNAVAILABLE"))
			// No stale findings block when the funnel did not run.
			Expect(workflow).NotTo(ContainSubstring("ALREADY RUN"))
		})
	})

	Describe("frontmatter stripping", func() {
		It("strips YAML frontmatter keys and preserves body", func() {
			writePlugin(fakePlugin)

			instructions, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"standard",
				"main",
				true,
				"{}",
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).NotTo(HaveOccurred())

			workflow := instructions[0].Content
			Expect(workflow).NotTo(ContainSubstring("description:"))
			Expect(workflow).NotTo(ContainSubstring("allowed-tools:"))
			Expect(workflow).To(ContainSubstring("Procedure body line 1."))
			Expect(workflow).To(ContainSubstring("Procedure body line 2."))
		})
	})

	Describe("no frontmatter", func() {
		It("assembles body unchanged when no leading frontmatter", func() {
			noFrontmatter := "# PR Review\n\nBody without frontmatter.\n"
			writePlugin(noFrontmatter)

			instructions, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"standard",
				"main",
				true,
				"{}",
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).NotTo(HaveOccurred())

			workflow := instructions[0].Content
			Expect(workflow).To(ContainSubstring("Body without frontmatter."))
		})
	})

	Describe("plugin missing", func() {
		It("returns an error containing 'read plugin command file'", func() {
			// no file written — cmdDir exists but pr-review.md does not
			_, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"standard",
				"main",
				true,
				"{}",
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("read plugin command file"))
		})
	})

	Describe("empty baseRef", func() {
		It("returns an error containing 'base_ref'", func() {
			_, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"standard",
				"",
				true,
				"{}",
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("base_ref"))
		})
	})

	Describe("empty reviewMode", func() {
		It("returns an error containing 'reviewMode'", func() {
			_, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"",
				"main",
				true,
				"{}",
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("reviewMode"))
		})
	})

	Describe("time budget wrap-up contract", func() {
		It("assembles the wrap-up contract into the prompt the runner receives", func() {
			writePlugin(fakePlugin)

			instructions, err := prompts.BuildExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"standard",
				"main",
				true,
				sampleFindings,
				"",
				libtime.Duration(25*time.Minute),
			)
			Expect(err).NotTo(HaveOccurred())

			workflow := instructions[0].Content
			// The budget reaches the prompt as a rendered duration string (25m).
			Expect(workflow).To(ContainSubstring("25m"))
			// The wrap-up wording: stop at the budget and disposition every
			// ## Plan concern with one of the mutually exclusive enum values.
			Expect(workflow).To(ContainSubstring("not-an-issue"))
			Expect(workflow).To(ContainSubstring("not-verified"))
			Expect(workflow).To(ContainSubstring("mutually exclusive"))
			Expect(workflow).To(ContainSubstring("STOP"))
			Expect(workflow).To(ContainSubstring("time budget"))
		})
	})

	Describe("output-format schema", func() {
		It(
			"wires the embedded concerns_addressed object schema into the output-format instruction",
			func() {
				writePlugin(fakePlugin)

				instructions, err := prompts.BuildExecutionInstructions(
					ctx,
					claudelib.ClaudeConfigDir(tmpDir),
					"standard",
					"main",
					true,
					sampleFindings,
					"",
					libtime.Duration(25*time.Minute),
				)
				Expect(err).NotTo(HaveOccurred())

				outputFormat := instructions[1].Content
				// The runner receives the embedded schema, not just a doc edit: each
				// comment carries the new blocking fields, and severity is demoted to
				// a sorting/labeling role that never decides the verdict.
				Expect(outputFormat).To(ContainSubstring("\"blocking\""))
				Expect(outputFormat).To(ContainSubstring("blocking_reason"))
				Expect(outputFormat).To(ContainSubstring("never decides the verdict"))
				// The runner receives the embedded schema, not just a doc edit: each
				// concern is an object with a structured disposition enum.
				Expect(outputFormat).To(ContainSubstring("\"disposition\""))
				Expect(outputFormat).To(ContainSubstring("not-an-issue"))
				Expect(outputFormat).To(ContainSubstring("not-verified"))
				Expect(outputFormat).To(ContainSubstring("\"disposition\": \"addressed\""))
			},
		)

		It(
			"declares exactly the disposition values the gate accepts",
			func() {
				writePlugin(fakePlugin)

				instructions, err := prompts.BuildExecutionInstructions(
					ctx,
					claudelib.ClaudeConfigDir(tmpDir),
					"standard",
					"main",
					true,
					sampleFindings,
					"",
					libtime.Duration(25*time.Minute),
				)
				Expect(err).NotTo(HaveOccurred())

				outputFormat := instructions[1].Content
				// pkg.HasUnverifiedConcerns switches on exactly these three
				// disposition values; a drift between the enum the model reads here
				// and the switch the gate runs demotes every approve fail-safe —
				// this is the only pre-deploy guard between the two.
				Expect(outputFormat).To(ContainSubstring("addressed"))
				Expect(outputFormat).To(ContainSubstring("not-an-issue"))
				Expect(outputFormat).To(ContainSubstring("not-verified"))
			},
		)

		It(
			"assembles the blocking roll-up footer into the workflow instruction",
			func() {
				writePlugin(fakePlugin)

				instructions, err := prompts.BuildExecutionInstructions(
					ctx,
					claudelib.ClaudeConfigDir(tmpDir),
					"standard",
					"main",
					true,
					sampleFindings,
					"",
					libtime.Duration(25*time.Minute),
				)
				Expect(err).NotTo(HaveOccurred())

				workflow := instructions[0].Content
				// The footer rewrite is wired into the prompt the runner receives,
				// not a comment edit: blocking conditions, non-blocking categories,
				// and the removed severity map all land in the assembled workflow.
				Expect(workflow).To(ContainSubstring("blocking: true"))
				Expect(workflow).To(ContainSubstring("never work or never"))
				Expect(workflow).To(ContainSubstring("surface it, don't block"))
				Expect(workflow).NotTo(ContainSubstring("Severity map (deterministic)"))
			},
		)
	})
})

var _ = Describe("BuildChunkExecutionInstructions", func() {
	var (
		ctx    context.Context
		tmpDir string
		cmdDir string
	)

	const fakePlugin = "---\ndescription: Test plugin\nallowed-tools: Task\n---\n# PR Review\n\nProcedure body line 1.\n"

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		tmpDir, err = os.MkdirTemp("", "prompts-chunk-test-*")
		Expect(err).NotTo(HaveOccurred())

		cmdDir = filepath.Join(tmpDir, "plugins", "marketplaces", "coding", "commands")
		Expect(os.MkdirAll(cmdDir, 0750)).To(Succeed())
		Expect(
			os.WriteFile(filepath.Join(cmdDir, "pr-review.md"), []byte(fakePlugin), 0600),
		).To(Succeed())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
	})

	It("scopes the prompt to the chunk's files and carries the chunk's findings", func() {
		instructions, err := prompts.BuildChunkExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"standard",
			"main",
			2,
			3,
			[]string{"pkg/a.go", "pkg/b.go"},
			sampleFindings,
			libtime.Duration(25*time.Minute),
			1,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(instructions).To(HaveLen(2))

		workflow := instructions[0].Content
		// The chunk-scope preamble names the chunk and its file list.
		Expect(workflow).To(ContainSubstring("## Chunk scope"))
		Expect(workflow).To(ContainSubstring("chunk 2/3"))
		Expect(workflow).To(ContainSubstring("- pkg/a.go"))
		Expect(workflow).To(ContainSubstring("- pkg/b.go"))
		// The chunk's own findings JSON is injected, and the shared assembly
		// (header + plugin procedure + footers) still runs.
		Expect(workflow).To(ContainSubstring(sampleFindings))
		Expect(workflow).To(ContainSubstring("Procedure body line 1."))
		Expect(workflow).To(ContainSubstring("TARGET_BRANCH"))
		Expect(workflow).To(ContainSubstring("## Final step — emit verdict JSON"))
		// The chunked path shares the header, so the round-trip budget statements
		// reach it too — a chunk review pays the same per-trip wait.
		Expect(workflow).To(ContainSubstring("Environment — already verified, do not re-check"))
		Expect(workflow).To(ContainSubstring("Round trips are the budget"))
	})

	It("rejects an empty base_ref like the unscoped builder", func() {
		_, err := prompts.BuildChunkExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"standard",
			"",
			1,
			1,
			[]string{"pkg/a.go"},
			sampleFindings,
			libtime.Duration(25*time.Minute),
			1,
		)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("base_ref is empty"))
	})

	It("rejects an empty reviewMode like the unscoped builder", func() {
		_, err := prompts.BuildChunkExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"",
			"main",
			1,
			1,
			[]string{"pkg/a.go"},
			sampleFindings,
			libtime.Duration(25*time.Minute),
			1,
		)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("reviewMode is empty"))
	})

	It(
		"states the chunk's own budget and warns about the shared worktree at concurrency 3",
		func() {
			instructions, err := prompts.BuildChunkExecutionInstructions(
				ctx,
				claudelib.ClaudeConfigDir(tmpDir),
				"standard",
				"main",
				1,
				2,
				[]string{"pkg/a.go", "pkg/b.go"},
				sampleFindings,
				libtime.Duration(24*time.Minute),
				3,
			)
			Expect(err).NotTo(HaveOccurred())

			workflow := instructions[0].Content
			Expect(workflow).To(ContainSubstring("## Chunk scope"))
			Expect(workflow).To(ContainSubstring("chunk 1/2"))
			Expect(workflow).To(ContainSubstring("- pkg/a.go"))
			Expect(workflow).To(ContainSubstring("- pkg/b.go"))
			Expect(workflow).To(ContainSubstring("shared"))
			Expect(workflow).To(ContainSubstring("concurrently"))
			Expect(workflow).To(ContainSubstring("`git fetch`"))
			Expect(workflow).To(ContainSubstring("`git worktree`"))
			Expect(workflow).To(ContainSubstring("`git branch`"))
			Expect(workflow).To(ContainSubstring("`rm -rf`"))
			// The chunk's own budget, never the whole-review budget.
			Expect(workflow).To(ContainSubstring("24m"))
			Expect(workflow).NotTo(ContainSubstring("25m"))
		},
	)

	It("omits the shared-worktree notice at concurrency 1", func() {
		instructions, err := prompts.BuildChunkExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"standard",
			"main",
			1,
			2,
			[]string{"pkg/a.go", "pkg/b.go"},
			sampleFindings,
			libtime.Duration(24*time.Minute),
			1,
		)
		Expect(err).NotTo(HaveOccurred())

		workflow := instructions[0].Content
		Expect(workflow).To(ContainSubstring("24m"))
		// The notice is identified by its heading and its own sentence, not by the
		// bare command names: the shared pre-filled header also names `git fetch`
		// and `git branch` — as commands the model must NOT run to re-verify a
		// checkout the host already prepared — so a token-level assertion would
		// fire on the header and stop testing the notice at all.
		Expect(workflow).NotTo(ContainSubstring("## Shared worktree"))
		Expect(workflow).NotTo(ContainSubstring("This worktree is shared with other chunk reviews"))
		Expect(workflow).NotTo(ContainSubstring("`rm -rf`"))
	})
})

var _ = Describe("Lock check footer", func() {
	var (
		ctx    context.Context
		tmpDir string
		cmdDir string
	)

	const lockTestPlugin = "---\ndescription: Test plugin\n---\n# PR Review\n\nProcedure body line 1.\n"

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		tmpDir, err = os.MkdirTemp("", "prompts-lock-test-*")
		Expect(err).NotTo(HaveOccurred())

		cmdDir = filepath.Join(tmpDir, "plugins", "marketplaces", "coding", "commands")
		Expect(os.MkdirAll(cmdDir, 0750)).To(Succeed())
		Expect(
			os.WriteFile(filepath.Join(cmdDir, "pr-review.md"), []byte(lockTestPlugin), 0600),
		).To(Succeed())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
	})

	It("names the host lock check in the single-run prompt", func() {
		instructions, err := prompts.BuildExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"standard",
			"main",
			true,
			sampleFindings,
			"",
			libtime.Duration(25*time.Minute),
		)
		Expect(err).NotTo(HaveOccurred())

		workflow := instructions[0].Content
		Expect(
			workflow,
		).To(ContainSubstring("verifies the task's lock right before the review is posted"))
		Expect(workflow).To(ContainSubstring("the review is not posted and the loss is reported"))
	})

	It("names the host lock check in the chunk prompt", func() {
		instructions, err := prompts.BuildChunkExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"standard",
			"main",
			1,
			2,
			[]string{"pkg/a.go"},
			sampleFindings,
			libtime.Duration(25*time.Minute),
			1,
		)
		Expect(err).NotTo(HaveOccurred())

		workflow := instructions[0].Content
		Expect(
			workflow,
		).To(ContainSubstring("verifies the task's lock right before the review is posted"))
		Expect(workflow).To(ContainSubstring("the review is not posted and the loss is reported"))
	})

	It("never embeds the LOCK_CHECK_SECRET value in the assembled prompt", func() {
		const secret = "distinctive-lock-check-secret-value"
		Expect(os.Setenv("LOCK_CHECK_SECRET", secret)).To(Succeed())
		defer func() { _ = os.Unsetenv("LOCK_CHECK_SECRET") }()

		single, err := prompts.BuildExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"standard",
			"main",
			true,
			sampleFindings,
			"",
			libtime.Duration(25*time.Minute),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(single[0].Content).NotTo(ContainSubstring(secret))

		chunk, err := prompts.BuildChunkExecutionInstructions(
			ctx,
			claudelib.ClaudeConfigDir(tmpDir),
			"standard",
			"main",
			1,
			2,
			[]string{"pkg/a.go"},
			sampleFindings,
			libtime.Duration(25*time.Minute),
			1,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(chunk[0].Content).NotTo(ContainSubstring(secret))
	})
})
