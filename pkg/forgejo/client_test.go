// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package forgejo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/bborbe/github-pr-review-agent/pkg/forgejo"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Client", func() {
	var (
		ctx    context.Context
		client forgejo.Client
		token  string
	)

	BeforeEach(func() {
		ctx = context.Background()
		token = "test-token-12345"
	})

	Context("NewClient", func() {
		It("creates a non-nil client with token", func() {
			client = forgejo.NewClient(token)
			Expect(client).NotTo(BeNil())
		})

		It("implements Client interface", func() {
			var _ forgejo.Client = forgejo.NewClient(token) //nolint:staticcheck
		})
	})

	Context("GetPRBranches", func() {
		var (
			server   *httptest.Server
			branches forgejo.PRBranches
			err      error
		)

		JustBeforeEach(func() {
			client = forgejo.NewClient(token)
			branches, err = client.GetPRBranches(ctx, server.URL, "data", "cdb-config", 123)
		})

		AfterEach(func() {
			if server != nil {
				server.Close()
			}
		})

		Context("successful response", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						Expect(r.Method).To(Equal(http.MethodGet))
						Expect(
							r.URL.Path,
						).To(Equal("/api/v1/repos/data/cdb-config/pulls/123"))
						Expect(r.Header.Get("Authorization")).To(Equal("token " + token))

						response := map[string]interface{}{
							"head": map[string]interface{}{"ref": "feature/my-branch"},
							"base": map[string]interface{}{"ref": "master"},
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						_ = json.NewEncoder(w).Encode(response)
					}),
				)
			})

			It("returns the source and target branch names", func() {
				Expect(err).To(BeNil())
				Expect(branches.Source).To(Equal("feature/my-branch"))
				Expect(branches.Target).To(Equal("master"))
			})
		})

		Context("401 Unauthorized", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusUnauthorized)
					}),
				)
			})

			It("returns authentication error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("authentication failed"))
				Expect(err.Error()).NotTo(ContainSubstring(token))
			})
		})

		Context("403 Forbidden", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusForbidden)
					}),
				)
			})

			It("returns permission error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("insufficient permissions"))
				Expect(err.Error()).NotTo(ContainSubstring(token))
			})
		})

		Context("404 Not Found", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusNotFound)
					}),
				)
			})

			It("returns not found error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("PR not found"))
				Expect(err.Error()).To(ContainSubstring("data/cdb-config/pulls/123"))
				Expect(err.Error()).NotTo(ContainSubstring(token))
			})
		})

		Context("empty source branch in response", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						response := map[string]interface{}{
							"head": map[string]interface{}{"ref": ""},
							"base": map[string]interface{}{"ref": "master"},
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						_ = json.NewEncoder(w).Encode(response)
					}),
				)
			})

			It("returns error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("missing source branch"))
			})
		})

		Context("empty target branch in response", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						response := map[string]interface{}{
							"head": map[string]interface{}{"ref": "feature/my-branch"},
							"base": map[string]interface{}{"ref": ""},
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						_ = json.NewEncoder(w).Encode(response)
					}),
				)
			})

			It("returns error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("missing target branch"))
			})
		})

		Context("invalid JSON response", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write([]byte("invalid json"))
					}),
				)
			})

			It("returns parse error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("failed to parse"))
			})
		})

		Context("context cancellation", func() {
			It("respects cancelled context", func() {
				cancelCtx, cancel := context.WithCancel(ctx)
				cancel()

				testServer := httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusOK)
					}),
				)
				defer testServer.Close()

				client := forgejo.NewClient(token)
				_, err := client.GetPRBranches(cancelCtx, testServer.URL, "data", "cdb-config", 123)

				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("context canceled"))
			})
		})
	})

	Context("PostComment", func() {
		var (
			server *httptest.Server
			err    error
		)

		JustBeforeEach(func() {
			client = forgejo.NewClient(token)
			err = client.PostComment(ctx, server.URL, "data", "cdb-config", 123, "Test comment")
		})

		AfterEach(func() {
			if server != nil {
				server.Close()
			}
		})

		Context("successful response", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						Expect(r.Method).To(Equal(http.MethodPost))
						Expect(
							r.URL.Path,
						).To(Equal("/api/v1/repos/data/cdb-config/issues/123/comments"))
						Expect(r.Header.Get("Authorization")).To(Equal("token " + token))
						Expect(r.Header.Get("Content-Type")).To(Equal("application/json"))

						var body map[string]string
						Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
						Expect(body["body"]).To(Equal("Test comment"))

						w.WriteHeader(http.StatusCreated)
					}),
				)
			})

			It("posts comment successfully", func() {
				Expect(err).To(BeNil())
			})
		})

		Context("401 Unauthorized", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusUnauthorized)
					}),
				)
			})

			It("returns authentication error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("authentication failed"))
			})
		})
	})

	Context("Approve", func() {
		var (
			server *httptest.Server
			err    error
		)

		JustBeforeEach(func() {
			client = forgejo.NewClient(token)
			err = client.Approve(ctx, server.URL, "data", "cdb-config", 123, "looks good")
		})

		AfterEach(func() {
			if server != nil {
				server.Close()
			}
		})

		Context("successful response", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						Expect(r.Method).To(Equal(http.MethodPost))
						Expect(
							r.URL.Path,
						).To(Equal("/api/v1/repos/data/cdb-config/pulls/123/reviews"))
						Expect(r.Header.Get("Authorization")).To(Equal("token " + token))
						Expect(r.Header.Get("Content-Type")).To(Equal("application/json"))

						var body map[string]string
						Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
						Expect(body["event"]).To(Equal("APPROVED"))
						Expect(body["body"]).To(Equal("looks good"))

						w.WriteHeader(http.StatusOK)
					}),
				)
			})

			It("posts an APPROVED review", func() {
				Expect(err).To(BeNil())
			})
		})

		Context("403 Forbidden", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusForbidden)
					}),
				)
			})

			It("returns permission error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("insufficient permissions"))
			})
		})

		Context("404 Not Found", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusNotFound)
					}),
				)
			})

			It("returns not found error", func() {
				Expect(err).NotTo(BeNil())
				Expect(err.Error()).To(ContainSubstring("PR not found"))
			})
		})
	})

	Context("NeedsWork", func() {
		var (
			server *httptest.Server
			err    error
		)

		JustBeforeEach(func() {
			client = forgejo.NewClient(token)
			err = client.NeedsWork(ctx, server.URL, "data", "cdb-config", 123, "please fix")
		})

		AfterEach(func() {
			if server != nil {
				server.Close()
			}
		})

		Context("successful response", func() {
			BeforeEach(func() {
				server = httptest.NewServer(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						Expect(r.Method).To(Equal(http.MethodPost))
						Expect(
							r.URL.Path,
						).To(Equal("/api/v1/repos/data/cdb-config/pulls/123/reviews"))

						var body map[string]string
						Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
						Expect(body["event"]).To(Equal("REQUEST_CHANGES"))
						Expect(body["body"]).To(Equal("please fix"))

						w.WriteHeader(http.StatusOK)
					}),
				)
			})

			It("posts a REQUEST_CHANGES review", func() {
				Expect(err).To(BeNil())
			})
		})
	})

	Context("buildURL via production host", func() {
		It("upgrades plain http:// to https:// for non-loopback hosts", func() {
			client := forgejo.NewClient(token)
			cancelCtx, cancel := context.WithCancel(ctx)
			cancel()
			_, err := client.GetPRBranches(
				cancelCtx,
				"http://forgejo.example.com",
				"data",
				"cdb-config",
				1,
			)
			Expect(err).NotTo(BeNil())
			Expect(err.Error()).To(ContainSubstring("https://forgejo.example.com"))
		})
	})
})
