// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bborbe/github-pr-review-agent/mocks"
	pkg "github.com/bborbe/github-pr-review-agent/pkg"
	libtime "github.com/bborbe/time"
)

func dod2LockRequest(
	t *testing.T,
	method, url string,
	body any,
) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func dod2TakeLock(
	t *testing.T,
	base, taskID, lockID, lockJob string,
) {
	t.Helper()
	validUntil := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
	status, body := dod2LockRequest(
		t,
		http.MethodPost,
		fmt.Sprintf("%s/api/v1/tasks/%s/lock", base, taskID),
		map[string]any{
			"lock_cluster":     "probe",
			"lock_job":         lockJob,
			"lock_id":          lockID,
			"lock_valid_until": validUntil,
			"lock_keys":        []string{"task/" + taskID},
		},
	)
	t.Logf("take lock_id=%s lock_job=%s -> %d %s", lockID, lockJob, status, body)
	if status != http.StatusOK {
		t.Fatalf("take lock_id=%s status=%d body=%s", lockID, status, body)
	}
}

func dod2ReleaseLock(t *testing.T, base, taskID, lockID string) {
	t.Helper()
	status, body := dod2LockRequest(
		t,
		http.MethodDelete,
		fmt.Sprintf("%s/api/v1/tasks/%s/lock?lock_id=%s", base, taskID, lockID),
		nil,
	)
	t.Logf("release lock_id=%s -> %d %s", lockID, status, body)
	if status != http.StatusOK {
		t.Fatalf("release lock_id=%s status=%d body=%s", lockID, status, body)
	}
}

// TestLockDod2ReviewPoster drives the real github-pr-review-agent lock-check
// poster against the released vault-api and git-rest on a throwaway remote:
// the holder's post is allowed, and after the lock is replaced the old
// holder's post is blocked.
func TestLockDod2ReviewPoster(t *testing.T) {
	base := strings.TrimRight(os.Getenv("LOCK_DOD2_VAULT_URL"), "/")
	taskID := os.Getenv("LOCK_DOD2_TASK_ID")
	if base == "" || taskID == "" {
		t.Skip("LOCK_DOD2_VAULT_URL/TASK_ID not set; run via hack/lock-dod2-probe.sh")
	}
	checkURL := fmt.Sprintf("%s/api/v1/tasks/%s/lock", base, taskID)

	dod2TakeLock(t, base, taskID, "lock-holder-1", "job-holder")
	holderCfg := pkg.LockCheckConfig{
		URL:         checkURL,
		LockID:      "lock-holder-1",
		Secret:      "probe-secret",
		TaskID:      taskID,
		Now:         libtime.NewCurrentDateTime(),
		JobDeadline: func() time.Time { return time.Now().Add(10 * time.Minute) },
	}
	holderNext := &mocks.PrPoster{}
	holderNext.PostReturns(pkg.PostResult{Outcome: "success", ReviewID: 42})
	holderPoster := pkg.NewLockCheckingPoster(holderNext, holderCfg)
	holderResult := holderPoster.Post(context.Background(), pkg.PostRequest{})
	t.Logf(
		"holder post: outcome=%s failureStep=%s error=%s calls=%d",
		holderResult.Outcome, holderResult.FailureStep,
		holderResult.ErrorMessage, holderNext.PostCallCount(),
	)
	if holderResult.Outcome != "success" || holderNext.PostCallCount() != 1 {
		t.Fatalf("holder post not allowed: result=%+v calls=%d",
			holderResult, holderNext.PostCallCount())
	}

	dod2ReleaseLock(t, base, taskID, "lock-holder-1")
	dod2TakeLock(t, base, taskID, "lock-holder-2", "job-other")

	replacedNext := &mocks.PrPoster{}
	replacedPoster := pkg.NewLockCheckingPoster(replacedNext, holderCfg)
	replacedResult := replacedPoster.Post(context.Background(), pkg.PostRequest{})
	t.Logf(
		"replaced lock post: outcome=%s failureStep=%s error=%s calls=%d",
		replacedResult.Outcome, replacedResult.FailureStep,
		replacedResult.ErrorMessage, replacedNext.PostCallCount(),
	)
	if replacedNext.PostCallCount() != 0 {
		t.Fatalf("replaced lock post allowed: calls=%d", replacedNext.PostCallCount())
	}
	if replacedResult.FailureStep != "lock_check" {
		t.Fatalf("replaced lock failureStep=%q, want lock_check", replacedResult.FailureStep)
	}
}
