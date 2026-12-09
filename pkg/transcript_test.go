// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
	"github.com/bborbe/github-pr-review-agent/mocks"
	pkg "github.com/bborbe/github-pr-review-agent/pkg"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// transcriptJSONL renders transcript entries for the reader under test. Each
// argument is one line's raw JSON; the helper joins them the way the CLI writes
// the file.
func transcriptJSONL(lines ...string) string {
	joined := ""
	for _, line := range lines {
		joined += line + "\n"
	}
	return joined
}

// assistantText renders one assistant transcript entry carrying a single text
// block.
func assistantText(text string) string {
	return `{"type":"assistant","message":{"content":[{"type":"text","text":` +
		mustJSONString(text) + `}]}}`
}

// mustJSONString quotes s as a JSON string literal.
func mustJSONString(s string) string {
	b, err := json.Marshal(s)
	Expect(err).NotTo(HaveOccurred())
	return string(b)
}

var _ = Describe("transcriptReviewText", func() {
	var tempDir string

	const cleanVerdict = "```json\n" +
		`{"verdict":"approve","summary":"Clean.",` +
		`"comments":[],` +
		`"concerns_addressed":[{"concern":"a","disposition":"addressed"}]}` +
		"\n```"

	writeTranscript := func(sessionID, body string) {
		dir := filepath.Join(tempDir, "projects", "-work-abc")
		Expect(os.MkdirAll(dir, 0o750)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, sessionID+".jsonl"), []byte(body), 0o600)).
			To(Succeed())
	}

	BeforeEach(func() {
		var err error
		tempDir, err = os.MkdirTemp("", "transcript-test-")
		Expect(err).NotTo(HaveOccurred())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tempDir)).To(Succeed())
	})

	It("returns the last assistant text that carries a verdict block", func() {
		writeTranscript("sess-1", transcriptJSONL(
			`{"type":"user","message":{"content":[{"type":"text","text":"please review"}]}}`,
			assistantText("I will look at the diff."),
			assistantText(cleanVerdict),
			assistantText("The review is complete."),
		))
		Expect(pkg.TranscriptReviewTextForTest(tempDir, "sess-1")).To(Equal(cleanVerdict))
	})

	It("ignores a verdict block in a user entry", func() {
		// The prompt itself carries a JSON example; only assistant text is evidence.
		writeTranscript("sess-2", transcriptJSONL(
			`{"type":"user","message":{"content":[{"type":"text","text":`+
				mustJSONString(cleanVerdict)+`}]}}`,
			assistantText("The review is complete."),
		))
		Expect(pkg.TranscriptReviewTextForTest(tempDir, "sess-2")).To(BeEmpty())
	})

	It("returns empty when there is no transcript", func() {
		Expect(pkg.TranscriptReviewTextForTest(tempDir, "missing")).To(BeEmpty())
	})

	It("returns empty for a session id that is not a safe file name", func() {
		writeTranscript("sess-3", transcriptJSONL(assistantText(cleanVerdict)))
		Expect(pkg.TranscriptReviewTextForTest(tempDir, "../../etc/passwd")).To(BeEmpty())
	})

	It("skips unparseable lines and keeps scanning", func() {
		writeTranscript("sess-4", transcriptJSONL(
			"not json at all",
			assistantText(cleanVerdict),
		))
		Expect(pkg.TranscriptReviewTextForTest(tempDir, "sess-4")).To(Equal(cleanVerdict))
	})

	It("ignores non-text content blocks", func() {
		writeTranscript("sess-5", transcriptJSONL(
			`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1"}]}}`,
		))
		Expect(pkg.TranscriptReviewTextForTest(tempDir, "sess-5")).To(BeEmpty())
	})
})

var _ = Describe("reviewRunText", func() {
	var (
		ctx     context.Context
		tempDir string
	)

	const (
		cleanVerdict = "```json\n" +
			`{"verdict":"approve","comments":[],` +
			`"concerns_addressed":[{"concern":"a","disposition":"addressed"}]}` +
			"\n```"
		closingRemark = "That failure came from the background task after the worktree was " +
			"removed. The review is complete."
	)

	writeTranscript := func(sessionID, body string) {
		dir := filepath.Join(tempDir, "projects", "-work-abc")
		Expect(os.MkdirAll(dir, 0o750)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, sessionID+".jsonl"), []byte(body), 0o600)).
			To(Succeed())
	}

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		tempDir, err = os.MkdirTemp("", "review-run-text-")
		Expect(err).NotTo(HaveOccurred())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tempDir)).To(Succeed())
	})

	It("recovers the review the final result left behind", func() {
		// The production shape this exists for: the run's final text is a closing
		// remark with no review content, while the verdict was emitted earlier.
		writeTranscript("sess-a", transcriptJSONL(
			assistantText(cleanVerdict),
			assistantText(closingRemark),
		))
		recovered := pkg.ReviewRunTextForTest(
			ctx,
			claudelib.ClaudeConfigDir(tempDir),
			closingRemark,
			&claudelib.ClaudeResult{Result: closingRemark, SessionID: "sess-a"},
		)
		Expect(recovered).To(Equal(cleanVerdict))
	})

	It("keeps a body that already carries a review", func() {
		writeTranscript("sess-b", transcriptJSONL(assistantText(cleanVerdict)))
		recovered := pkg.ReviewRunTextForTest(
			ctx,
			claudelib.ClaudeConfigDir(tempDir),
			"### Must Fix\n\n- a real finding",
			&claudelib.ClaudeResult{SessionID: "sess-b"},
		)
		Expect(recovered).To(Equal("### Must Fix\n\n- a real finding"))
	})

	It("keeps the body when the transcript holds no verdict", func() {
		writeTranscript("sess-c", transcriptJSONL(assistantText("nothing to report")))
		recovered := pkg.ReviewRunTextForTest(
			ctx,
			claudelib.ClaudeConfigDir(tempDir),
			closingRemark,
			&claudelib.ClaudeResult{SessionID: "sess-c"},
		)
		Expect(recovered).To(Equal(closingRemark))
	})

	It("keeps the body when the run reported no session", func() {
		recovered := pkg.ReviewRunTextForTest(
			ctx,
			claudelib.ClaudeConfigDir(tempDir),
			closingRemark,
			&claudelib.ClaudeResult{Result: closingRemark},
		)
		Expect(recovered).To(Equal(closingRemark))
	})

	It("keeps the body when no config dir is configured", func() {
		recovered := pkg.ReviewRunTextForTest(
			ctx,
			"",
			closingRemark,
			&claudelib.ClaudeResult{SessionID: "sess-d"},
		)
		Expect(recovered).To(Equal(closingRemark))
	})

	It("carries a recovered clean review through to a posted APPROVE", func() {
		// The composition the finding was about: the recovered transcript text must
		// be what the post path parses, so a clean run posts instead of skipping.
		const planMD = "---\nref: abc123\ntrigger_count: 1\n---\n\n" +
			"Review the pull request at https://github.com/o/r/pull/1.\n\n" +
			"## Plan\n\n```json\n" +
			`{"pr_url":"https://github.com/o/r/pull/1","concerns":[` +
			`{"area":"tests","file":"a_test.go","note":"coverage"}]}` +
			"\n```\n"
		writeTranscript("sess-e", transcriptJSONL(
			assistantText(cleanVerdict),
			assistantText(closingRemark),
		))
		md, err := agentlib.ParseMarkdown(ctx, planMD)
		Expect(err).NotTo(HaveOccurred())

		recovered := pkg.ReviewRunTextForTest(
			ctx,
			claudelib.ClaudeConfigDir(tempDir),
			closingRemark,
			&claudelib.ClaudeResult{Result: closingRemark, SessionID: "sess-e"},
		)

		fakePoster := &mocks.PrPoster{}
		fakePoster.PostReturns(pkg.PostResult{Outcome: "success", ReviewID: 7})
		_, err = pkg.PostAndRouteWithRunTextForTest(
			ctx,
			fakePoster,
			md,
			"https://github.com/o/r/pull/1",
			"",
			time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC),
			true,
			recovered,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(fakePoster.PostCallCount()).To(Equal(1))
		_, req := fakePoster.PostArgsForCall(0)
		Expect(req.Verdict).To(Equal(pkg.VerdictApprove))
		Expect(req.HeadSHA).To(Equal("abc123"))
	})
})
