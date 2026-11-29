// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package git

import (
	"context"
	"net"
	"strings"

	"github.com/bborbe/errors"
)

// transientGitSubstrings are the git stderr fragments that indicate a failure
// worth retrying — DNS, connection, TLS, HTTP 5xx/429 and pack-transfer
// problems that a second attempt can plausibly survive.
//
// TRADE-OFF: substring matching is pattern-based and brittle — git or the
// remote may rephrase these strings, silently changing what is retried. This is
// an interim contract until a typed sentinel error (or structured error code)
// is plumbed through the git package. Deliberately absent are generic phrases
// like "network error" or "clone failed": the classifier keys on real git
// output, not synthetic test strings.
var transientGitSubstrings = []string{
	"Could not resolve host",
	"Temporary failure in name resolution",
	"Connection timed out",
	"Connection reset",
	"Connection refused",
	"unable to connect",
	"early EOF",
	"RPC failed",
	"The remote end hung up",
	"unexpected disconnect",
	"TLS handshake timeout",
	"index-pack failed",
	"Operation timed out",
	"502 Bad Gateway",
	"503 Service Unavailable",
	"504 Gateway Timeout",
	"429",
}

// IsTransientGitError reports whether err is a git failure worth retrying:
// a context cancellation/deadline, a network-level error, or a known
// transient git stderr fragment. Returns false for nil, and false for a git
// authentication failure (callers check IsGitAuthFailure first).
func IsTransientGitError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	if IsGitAuthFailure(err) {
		return false
	}
	msg := err.Error()
	for _, sub := range transientGitSubstrings {
		if strings.Contains(msg, sub) {
			return true
		}
	}
	return false
}
