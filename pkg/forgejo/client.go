// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package forgejo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// PRBranches holds the source and target branch names of a pull request.
type PRBranches struct {
	Source string
	Target string
}

// Client interacts with the Forgejo (Gitea-compatible) REST API v1.
//
//counterfeiter:generate -o ../../mocks/forgejo-client.go --fake-name ForgejoClient . Client
type Client interface {
	GetPRBranches(ctx context.Context, host, owner, repo string, number int) (PRBranches, error)
	PostComment(ctx context.Context, host, owner, repo string, number int, body string) error
	Approve(ctx context.Context, host, owner, repo string, number int, body string) error
	NeedsWork(ctx context.Context, host, owner, repo string, number int, body string) error
}

// NewClient creates a Client that uses the Forgejo REST API.
// Token is used for token authentication.
func NewClient(token string) Client {
	return &httpClient{
		token:      token,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

type httpClient struct {
	token      string
	httpClient *http.Client
}

type prResponse struct {
	Head struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type issueCommentRequest struct {
	Body string `json:"body"`
}

// reviewEvent is a Forgejo pull-request review state.
type reviewEvent string

const (
	reviewEventApproved       reviewEvent = "APPROVED"
	reviewEventRequestChanges reviewEvent = "REQUEST_CHANGES"
)

type reviewRequest struct {
	Body  string      `json:"body"`
	Event reviewEvent `json:"event"`
}

// GetPRBranches fetches the source and target branch names for a pull request.
func (c *httpClient) GetPRBranches(
	ctx context.Context,
	host, owner, repo string,
	number int,
) (PRBranches, error) {
	url := c.buildURL(host, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner, repo, number))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return PRBranches{}, errors.Wrapf(ctx, err, "failed to create request")
	}

	req.Header.Set("Authorization", "token "+c.token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return PRBranches{}, errors.Wrapf(ctx, err, "request failed for %s", host)
	}
	defer resp.Body.Close()

	if err := checkResponseStatus(ctx, resp, host, owner, repo, number); err != nil {
		return PRBranches{}, errors.Wrap(ctx, err, "check response status")
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return PRBranches{}, errors.Wrapf(ctx, err, "failed to read response body")
	}

	var prResp prResponse
	if err := json.Unmarshal(body, &prResp); err != nil {
		return PRBranches{}, errors.Wrapf(ctx, err, "failed to parse response")
	}

	if prResp.Head.Ref == "" {
		return PRBranches{}, errors.Errorf(ctx, "PR response missing source branch")
	}
	if prResp.Base.Ref == "" {
		return PRBranches{}, errors.Errorf(ctx, "PR response missing target branch")
	}

	return PRBranches{
		Source: prResp.Head.Ref,
		Target: prResp.Base.Ref,
	}, nil
}

// PostComment posts a comment on a pull request.
func (c *httpClient) PostComment(
	ctx context.Context,
	host, owner, repo string,
	number int,
	body string,
) error {
	url := c.buildURL(
		host,
		fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d/comments", owner, repo, number),
	)

	jsonData, err := json.Marshal(issueCommentRequest{Body: body})
	if err != nil {
		return errors.Wrapf(ctx, err, "failed to marshal comment")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonData))
	if err != nil {
		return errors.Wrapf(ctx, err, "failed to create request")
	}

	req.Header.Set("Authorization", "token "+c.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "request failed for %s", host)
	}
	defer resp.Body.Close()

	if err := checkResponseStatus(ctx, resp, host, owner, repo, number); err != nil {
		return errors.Wrap(ctx, err, "check response status")
	}

	return nil
}

// Approve approves a pull request by posting an APPROVED review carrying body.
func (c *httpClient) Approve(
	ctx context.Context,
	host, owner, repo string,
	number int,
	body string,
) error {
	return c.postReview(ctx, host, owner, repo, number, body, reviewEventApproved)
}

// NeedsWork requests changes on a pull request by posting a REQUEST_CHANGES review.
func (c *httpClient) NeedsWork(
	ctx context.Context,
	host, owner, repo string,
	number int,
	body string,
) error {
	return c.postReview(ctx, host, owner, repo, number, body, reviewEventRequestChanges)
}

func (c *httpClient) postReview(
	ctx context.Context,
	host, owner, repo string,
	number int,
	body string,
	event reviewEvent,
) error {
	url := c.buildURL(
		host,
		fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/reviews", owner, repo, number),
	)

	jsonData, err := json.Marshal(reviewRequest{Body: body, Event: event})
	if err != nil {
		return errors.Wrapf(ctx, err, "failed to marshal review")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonData))
	if err != nil {
		return errors.Wrapf(ctx, err, "failed to create request")
	}

	req.Header.Set("Authorization", "token "+c.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "request failed for %s", host)
	}
	defer resp.Body.Close()

	if err := checkResponseStatus(ctx, resp, host, owner, repo, number); err != nil {
		return errors.Wrap(ctx, err, "check response status")
	}

	return nil
}

// buildURL constructs the full URL with scheme detection.
// Only loopback addresses are allowed to use http://; all other hosts are upgraded to https://.
func (c *httpClient) buildURL(host, path string) string {
	if strings.HasPrefix(host, "https://") {
		return host + path
	}
	if strings.HasPrefix(host, "http://") {
		// Allow http only for loopback (test servers); upgrade everything else.
		u := strings.TrimPrefix(host, "http://")
		if strings.HasPrefix(u, "127.0.0.1") || strings.HasPrefix(u, "localhost") ||
			strings.HasPrefix(u, "[::1]") {
			return host + path
		}
		return "https://" + u + path
	}
	return "https://" + host + path
}

// checkResponseStatus validates HTTP response status and returns appropriate errors.
// Token is intentionally excluded from error messages for security.
func checkResponseStatus(
	ctx context.Context,
	resp *http.Response,
	host, owner, repo string,
	number int,
) error {
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		return nil
	case http.StatusUnauthorized:
		return errors.Errorf(ctx, "authentication failed for %s", host)
	case http.StatusForbidden:
		return errors.Errorf(ctx, "insufficient permissions for %s", host)
	case http.StatusNotFound:
		return errors.Errorf(ctx, "PR not found: %s/%s/%s/pulls/%d", host, owner, repo, number)
	default:
		return errors.Errorf(ctx, "unexpected status %d from %s", resp.StatusCode, host)
	}
}
