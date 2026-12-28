// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"strings"

	gitignore "github.com/sabhiram/go-gitignore"
)

// ReviewIgnoreFilename is the repo-root path of the ignore file. It is also the
// one path no pattern may ever match — see NewReviewIgnoreMatcher.
const ReviewIgnoreFilename = ".reviewignore"

//counterfeiter:generate -o ../mocks/review-ignore-matcher.go --fake-name ReviewIgnoreMatcher . ReviewIgnoreMatcher

// ReviewIgnoreMatcher reports whether a repo-relative path is excluded from
// the review chunk inventory by the repo's `.reviewignore`.
type ReviewIgnoreMatcher interface {
	// Match reports whether path is excluded. path is repo-relative and
	// slash-separated.
	Match(path string) bool

	// Empty reports whether the matcher holds no patterns, so Match is false
	// for every path.
	Empty() bool
}

// NewReviewIgnoreMatcher builds a matcher from `.reviewignore` content with the
// same semantics as the watcher's size-gate exclusion: blank and comment lines
// are skipped, empty content excludes nothing, a pattern excludes a path under
// an excluded parent directory (matching git, where a parent exclusion cannot
// be re-included), and `.reviewignore` itself is never matched so the file
// cannot conceal edits to itself. CRLF line endings are normalised so a
// `.reviewignore` committed with Windows line endings still matches.
func NewReviewIgnoreMatcher(content []byte) ReviewIgnoreMatcher {
	rawLines := strings.Split(string(content), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		lines = append(lines, strings.TrimSuffix(line, "\r"))
	}
	patterns := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		patterns++
	}
	return &reviewIgnoreMatcher{
		ignore: gitignore.CompileIgnoreLines(lines...),
		empty:  patterns == 0,
	}
}

type reviewIgnoreMatcher struct {
	ignore *gitignore.GitIgnore
	empty  bool
}

// Match reports whether path is excluded by the parsed `.reviewignore`.
func (m *reviewIgnoreMatcher) Match(path string) bool {
	if path == ReviewIgnoreFilename {
		return false
	}
	if m.ignore.MatchesPath(path) {
		return true
	}
	return m.parentExcluded(path)
}

// parentExcluded reports whether any ancestor directory of path is excluded.
// The gitignore spec does not allow re-including a file under an excluded
// parent directory; the go-gitignore library re-includes it, so the ancestors
// are checked here to keep the agent and the watcher's size gate agreeing.
func (m *reviewIgnoreMatcher) parentExcluded(path string) bool {
	for i, r := range path {
		if r != '/' {
			continue
		}
		dir := path[:i]
		if m.ignore.MatchesPath(dir) || m.ignore.MatchesPath(dir+"/") {
			return true
		}
	}
	return false
}

// Empty reports whether the matcher holds no patterns.
func (m *reviewIgnoreMatcher) Empty() bool {
	return m.empty
}
