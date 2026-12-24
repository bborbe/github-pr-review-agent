// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main_test

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/gexec"
)

const (
	reviewURL = "https://github.com/bborbe/repo/pull/42"
	fakeKey   = "-----BEGIN PRIVATE KEY-----\nnot-a-real-key\n-----END PRIVATE KEY-----"
)

// review-pr.sh runs here with stubs for every program that reaches the network
// or a secret store, so the tests need no login and post nothing.
var _ = Describe("review-pr.sh", func() {
	var stubDir, stateDir string

	stub := func(name, body string) {
		path := filepath.Join(stubDir, name)
		Expect(
			os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700),
		).To(Succeed())
		// #nosec G306 -- test stub must be executable
	}
	pullRequest := func(state, isDraft string) {
		stub("gh", `echo '{"state":"`+state+`","isDraft":`+isDraft+
			`,"title":"fix: a \"quoted\" title","headRefOid":"0123456789abcdef","baseRefName":"master"}'`)
	}
	run := func(args ...string) *gexec.Session {
		cmd := exec.Command(
			"bash",
			append(
				[]string{"./review-pr.sh"},
				args...)...) // #nosec G204 -- fixed script, test arguments
		cmd.Env = []string{
			"PATH=" + stubDir + ":" + os.Getenv("PATH"),
			"HOME=" + stateDir,
			"REVIEW_STATE_DIR=" + stateDir,
			"ANTHROPIC_API_KEY=caller-key",
		}
		session, err := gexec.Start(cmd, GinkgoWriter, GinkgoWriter)
		Expect(err).NotTo(HaveOccurred())
		Eventually(session, "90s").Should(gexec.Exit())
		return session
	}

	BeforeEach(func() {
		if _, err := exec.LookPath("jq"); err != nil {
			Skip("review-pr.sh needs jq")
		}
		stubDir = GinkgoT().TempDir()
		stateDir = GinkgoT().TempDir()
		pullRequest("OPEN", "false")
		stub("claude", "echo coding")
		stub("uuidgen", "echo 11111111-2222-3333-4444-555555555555")
		stub("teamvault-cli", "echo '"+base64.StdEncoding.EncodeToString([]byte(fakeKey))+"'")
		// go build -mod=mod -o <binary> ./cmd/run-task: the built program is
		// itself a stub that records its environment and finishes the task.
		stub("go", `cat >"$4" <<'EOF'
#!/bin/sh
env >"$HOME/../run-env"
sed -e 's/^phase: .*/phase: done/' -e 's/^status: .*/status: completed/' "$TASK_FILE" >"$TASK_FILE.new"
mv "$TASK_FILE.new" "$TASK_FILE"
EOF
chmod 700 "$4"`)
	})

	DescribeTable("rejects wrong arguments with the usage text",
		func(args ...string) {
			session := run(args...)
			Expect(session.ExitCode()).To(Equal(2))
			Expect(session.Err).To(gbytes.Say("usage: review-pr.sh"))
		},
		Entry("no link"),
		Entry("unknown option", "--approve", reviewURL),
		Entry("two links", reviewURL, reviewURL),
		Entry("not a pull request", "https://github.com/bborbe/repo"),
		Entry("path in the repository name", "https://github.com/bborbe/../x/pull/1"),
	)

	It("refuses repositories of other owners", func() {
		session := run("https://github.com/other/repo/pull/42")
		Expect(session.ExitCode()).To(Equal(1))
		Expect(session.Err).To(gbytes.Say("refused: other/repo is not a bborbe repository"))
	})

	It("refuses a pull request that is not open", func() {
		pullRequest("MERGED", "false")
		session := run("--post", reviewURL)
		Expect(session.ExitCode()).To(Equal(1))
		Expect(session.Err).To(gbytes.Say("refused: bborbe/repo#42 is MERGED"))
	})

	It("refuses to post on a draft", func() {
		pullRequest("OPEN", "true")
		session := run("--post", reviewURL)
		Expect(session.ExitCode()).To(Equal(1))
		Expect(session.Err).To(gbytes.Say("refused: bborbe/repo#42 is a draft"))
	})

	It("stops when the App key cannot be read", func() {
		stub("teamvault-cli", "exit 1")
		session := run(reviewURL)
		Expect(session.ExitCode()).To(Equal(1))
		Expect(session.Err).To(gbytes.Say("could not read the GitHub App key"))
	})

	It("stops when a phase does not advance", func() {
		stub("go", `printf '#!/bin/sh\nexit 0\n' >"$4"; chmod 700 "$4"`)
		session := run(reviewURL)
		Expect(session.ExitCode()).To(Equal(1))
		Expect(session.Err).To(gbytes.Say("stopped: phase planning did not advance"))
	})

	DescribeTable("posts only when asked",
		func(skipPost string, args ...string) {
			session := run(args...)
			Expect(session.ExitCode()).To(Equal(0))
			Expect(session.Out).To(gbytes.Say("result: status=completed phase=done"))

			content, err := os.ReadFile(
				filepath.Join(stateDir, "run-env"),
			) // #nosec G304 -- test temp dir
			Expect(err).NotTo(HaveOccurred())
			env := strings.Split(string(content), "\n")
			Expect(env).To(ContainElement("SKIP_POST=" + skipPost))
			Expect(env).To(ContainElement("PHASE=planning"))
			Expect(env).NotTo(ContainElement(HavePrefix("ANTHROPIC_API_KEY=")))

			output := string(session.Out.Contents()) + string(session.Err.Contents())
			Expect(output).NotTo(ContainSubstring("not-a-real-key"))
		},
		Entry("without --post", "true", reviewURL),
		Entry("with --post", "false", "--post", reviewURL),
	)

	It("writes the pull request into the task file", func() {
		Expect(run(reviewURL).ExitCode()).To(Equal(0))
		files, err := filepath.Glob(
			filepath.Join(stateDir, "tasks", "bborbe-repo-42-01234567-*.md"),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(files).To(HaveLen(1))
		content, err := os.ReadFile(files[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(string(content)).To(SatisfyAll(
			ContainSubstring("clone_url: https://github.com/bborbe/repo.git\n"),
			ContainSubstring("ref: 0123456789abcdef\n"),
			ContainSubstring("base_ref: master\n"),
			ContainSubstring(`title: "fix: a \"quoted\" title"`+"\n"),
			Not(ContainSubstring("not-a-real-key")),
		))
	})
})
