// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
)

// maxTranscriptLineBytes bounds a single transcript line the scanner will read,
// matching the bound the agent library applies to the same file.
const maxTranscriptLineBytes = 10 * 1024 * 1024

// maxTranscriptSessionIDLength bounds the session id accepted as a file-name
// component.
const maxTranscriptSessionIDLength = 128

// transcriptLine is the subset of one transcript line the scan reads: the entry
// kind and the assistant message's text blocks. Nothing else is decoded.
type transcriptLine struct {
	Type    string `json:"type"`
	Message *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
}

// transcriptReviewText returns the last assistant text block in the session's
// transcript that carries a JSON verdict block, or "" when there is none.
//
// It exists because a run's final Result can be a closing remark — "the review
// is complete", a note about a background test — while the review itself, verdict
// block included, was emitted in an earlier assistant turn. That text is in
// neither Result nor Partial once the 16 KiB partial window has moved past it, so
// the transcript is the only place the evidence survives. Without it the post
// gate sees a body with no review content, calls the run "no review produced",
// and a clean review is never posted.
//
// The file is the one the agent library reads for InteractionCount: the same
// config dir, the same <session-id>.jsonl name, the same session-id validation.
// Every failure — an invalid id, no transcript, an unreadable or unparseable
// line — returns "", because this is a best-effort recovery and an absent
// transcript must never be read as an observation.
func transcriptReviewText(configDir, sessionID string) string {
	if !isValidTranscriptSessionID(sessionID) {
		return ""
	}
	matches, err := filepath.Glob(
		filepath.Join(configDir, "projects", "*", sessionID+".jsonl"),
	)
	if err != nil || len(matches) != 1 {
		return ""
	}
	file, err := os.Open(
		matches[0],
	) // #nosec G304 -- path confined to the config dir; session id validated
	if err != nil {
		return ""
	}
	defer file.Close()

	var best string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1024*1024), maxTranscriptLineBytes)
	for scanner.Scan() {
		var entry transcriptLine
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue // unparseable line: skip it, never abandon the scan
		}
		if entry.Type != "assistant" || entry.Message == nil {
			continue
		}
		for _, content := range entry.Message.Content {
			if content.Type != "text" {
				continue
			}
			if _, _, ok := findVerdictBlock(content.Text); ok {
				best = content.Text
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ""
	}
	return best
}

// isValidTranscriptSessionID reports whether sessionID is safe to use as a
// file-name component: 1..128 characters from [A-Za-z0-9-]. The id arrives from a
// subprocess, so path separators, traversal sequences and glob metacharacters are
// all rejected.
func isValidTranscriptSessionID(sessionID string) bool {
	if sessionID == "" || len(sessionID) > maxTranscriptSessionIDLength {
		return false
	}
	for _, r := range sessionID {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-':
		default:
			return false
		}
	}
	return true
}
