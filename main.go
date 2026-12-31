// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command maintainer-agent-pr-reviewer is the Kafka entry point for the PR-review
// agent — spawned as a K8s Job by task/executor with TASK_CONTENT +
// TASK_ID + PHASE + KAFKA_BROKERS env. For local CLI mode (file-based),
// see cmd/run-task/main.go.
package main

import (
	"context"
	"net/http"
	"os"
	"time"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
	delivery "github.com/bborbe/agent/delivery"
	libmetrics "github.com/bborbe/agent/metrics"
	"github.com/bborbe/cqrs/base"
	"github.com/bborbe/errors"
	prpkg "github.com/bborbe/github-pr-review-agent/pkg"
	"github.com/bborbe/github-pr-review-agent/pkg/factory"
	"github.com/bborbe/github-pr-review-agent/pkg/git"
	"github.com/bborbe/github-pr-review-agent/pkg/github"
	"github.com/bborbe/github-pr-review-agent/pkg/githubapimetrics"
	"github.com/bborbe/github-pr-review-agent/pkg/githubauth"
	libkafka "github.com/bborbe/kafka"
	libsentry "github.com/bborbe/sentry"
	"github.com/bborbe/service"
	libtime "github.com/bborbe/time"
	"github.com/bborbe/vault/pkg/domain"
	"github.com/golang/glog"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/push"

	githubapp "github.com/bborbe/maintainer/githubapp"
	repoallowlist "github.com/bborbe/maintainer/repoallowlist"
)

const agentName = "pr-reviewer-agent"

// pushTimeout bounds the post-run metrics push. The push is the last thing the
// pod does, so an unbounded pushgateway call keeps the pod alive after its
// verdict and the K8s Job's ActiveDeadlineSeconds kills it, which the executor
// records as deadline_exceeded on a review that actually posted.
const pushTimeout = 10 * time.Second

// lockCheckTimeout bounds one vault-api lock check request (above vault-api's
// 10 s check timeout).
const lockCheckTimeout = 15 * time.Second

// waitForLockCheckRetry blocks for d or until ctx is done. Production passes
// this to LockCheckConfig.Wait; tests inject a fake.
func waitForLockCheckRetry(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return errors.Wrap(ctx, ctx.Err(), "wait for lock check retry")
	case <-timer.C:
		return nil
	}
}

func main() {
	app := &application{}
	os.Exit(service.Main(context.Background(), app, &app.SentryDSN, &app.SentryProxy))
}

type application struct {
	SentryDSN   string `required:"false" arg:"sentry-dsn"   env:"SENTRY_DSN"   usage:"SentryDSN"    display:"length"`
	SentryProxy string `required:"false" arg:"sentry-proxy" env:"SENTRY_PROXY" usage:"Sentry Proxy"`

	// Claude Code CLI configuration
	ClaudeConfigDir claudelib.ClaudeConfigDir `required:"false" arg:"claude-config-dir" env:"CLAUDE_CONFIG_DIR" usage:"Claude Code config directory" default:"~/.claude"`

	// Agent directory (contains .claude/ with CLAUDE.md and commands)
	AgentDir claudelib.AgentDir `required:"false" arg:"agent-dir" env:"AGENT_DIR" usage:"Agent directory with .claude/ config" default:"agent"`

	// Workdir paths for bare-clone cache and per-task worktrees
	ReposPath string `required:"false" arg:"repos-path" env:"REPOS_PATH" usage:"Root path for bare-clone cache"   default:"/repos"`
	WorkPath  string `required:"false" arg:"work-path"  env:"WORK_PATH"  usage:"Root path for per-task worktrees" default:"/work"`

	// Review depth passed to /coding:pr-review (short | standard | full)
	ReviewMode string `required:"false" arg:"review-mode" env:"REVIEW_MODE" usage:"Review depth: short | standard | full" default:"standard"`

	// MaxReviewDuration is the soft time budget for each Claude phase run
	// (planning, execution, ai_review), applied below the K8s Job hard deadline.
	// REVIEW_MAX_DURATION is validated at startup: it must parse as a duration
	// and be >= 60s. The default 25m sits below the executor's default
	// ZombieJobTimeoutSeconds (1800s) with headroom for salvage + Kafka delivery;
	// operators who lower zombieJobTimeoutSeconds must keep this below it.
	MaxReviewDuration libtime.Duration `required:"false" arg:"review-max-duration"    env:"REVIEW_MAX_DURATION"    usage:"Soft time budget per Claude phase run; keep below the K8s Job ActiveDeadlineSeconds / ZombieJobTimeoutSeconds (default 1800s) with headroom for salvage + Kafka delivery; must be >= 60s" default:"25m"`
	// PRStatePollInterval is how often a running execution / ai_review claude
	// call re-reads the PR state; a merged, closed or superseded PR cancels
	// the call mid-run. 0 disables the mid-run watch.
	PRStatePollInterval libtime.Duration `required:"false" arg:"pr-state-poll-interval" env:"PR_STATE_POLL_INTERVAL" usage:"How often a running review re-reads the PR state and stops when the PR merged, closed or moved; 0 disables"                                                                               default:"60s"`

	// Chunked review thresholds. A PR whose reviewable added lines exceed
	// ReviewChunkEngageAdditions is partitioned into bounded chunks; each value
	// must be >= 1 (none of them can disable chunking). Validated at startup.
	ReviewChunkEngageAdditions int `required:"false" arg:"review-chunk-engage-additions" env:"REVIEW_CHUNK_ENGAGE_ADDITIONS" usage:"Total reviewable added lines above which a PR is reviewed in chunks"                    default:"500"`
	ReviewChunkMaxAdditions    int `required:"false" arg:"review-chunk-max-additions"    env:"REVIEW_CHUNK_MAX_ADDITIONS"    usage:"Maximum added lines per review chunk"                                                   default:"300"`
	ReviewChunkMaxFiles        int `required:"false" arg:"review-chunk-max-files"        env:"REVIEW_CHUNK_MAX_FILES"        usage:"Maximum changed files per review chunk"                                                 default:"15"`
	ReviewChunkConcurrency     int `required:"false" arg:"review-chunk-concurrency"      env:"REVIEW_CHUNK_CONCURRENCY"      usage:"Maximum number of chunk reviews running at once; lower it when the model router queues" default:"3"`

	// Task content from agent pipeline
	TaskContent string `required:"true" arg:"task-content" env:"TASK_CONTENT" usage:"Raw task markdown from vault"`

	// Branch for Kafka result delivery
	Branch base.Branch `required:"true" arg:"branch" env:"BRANCH" usage:"branch"`

	// TopicPrefix selects the Kafka topic prefix used for CQRS topic construction
	// (e.g. "develop" / "master"); independent of Branch, which remains the
	// stage/image-tag identifier. Empty means unprefixed topics.
	TopicPrefix base.TopicPrefix `required:"false" arg:"topic-prefix" env:"TOPIC_PREFIX" usage:"Kafka topic prefix for CQRS topic construction"`

	// Phase to run (framework requires explicit phase)
	Phase domain.TaskPhase `required:"false" arg:"phase" env:"PHASE" usage:"Agent phase: planning | execution | ai_review" default:"execution"`

	// Kafka delivery (optional — only active when TASK_ID is set)
	KafkaBrokers libkafka.Brokers        `required:"false" arg:"kafka-brokers" env:"KAFKA_BROKERS" usage:"Comma separated list of Kafka brokers"`
	TaskID       agentlib.TaskIdentifier `required:"false" arg:"task-id"       env:"TASK_ID"       usage:"Agent task identifier for publishing results back to task controller"`

	// Task-file lock check. All three unset disables the check; with any one set
	// all three are required and a missing one fails closed. The secret is used
	// only as the X-Gateway-Secret header and never enters a log or the model env.
	LockCheckURL    string `required:"false" arg:"lock-check-url"    env:"LOCK_CHECK_URL"    usage:"vault-api lock check URL for this task; empty disables the check"`
	LockID          string `required:"false" arg:"lock-id"           env:"LOCK_ID"           usage:"lock id this Job holds; required when the check URL is set"`
	LockCheckSecret string `required:"false" arg:"lock-check-secret" env:"LOCK_CHECK_SECRET" usage:"vault-api gateway secret for the lock check; never logged or passed to the model" display:"length"`

	// GitHub App authentication. The pod mints an installation access token at startup
	// and forwards it to the agent subprocess (gh CLI, git credential helper, repo manager,
	// and agent provider). App auth is the only supported auth path.
	AppID          int64  `required:"false" arg:"app-id"          env:"APP_ID"           usage:"GitHub App ID (numeric); required for App auth"`
	InstallationID int64  `required:"false" arg:"installation-id" env:"INSTALLATION_ID"  usage:"GitHub App Installation ID (numeric)"`
	PEMKeyFile     string `required:"false" arg:"pem-key-file"    env:"PEM_KEY_FILE"     usage:"Path to the GitHub App private key (PEM file mounted from k8s Secret)"`
	PEMKey         string `required:"false" arg:"pem-key"         env:"PEM_KEY"          usage:"GitHub App private key (PEM) as env var content; mutually exclusive with PEM_KEY_FILE" display:"length"`
	BotLogin       string `required:"false" arg:"bot-login"       env:"BOT_GITHUB_LOGIN" usage:"Bot identity used by githubposter (e.g. ben-s-pull-request-reviewer[bot])"                              default:"ben-s-pull-request-reviewer[bot]"`

	// HumanReviewOwner is the GitHub login stamped as the assignee on every record
	// this agent routes into human_review. Empty or malformed disables the stamp —
	// see ResolveHumanReviewOwner. The deploy supplies the value; the warning below
	// fires when it does not resolve to a usable login.
	HumanReviewOwner string `required:"false" arg:"human-review-owner" env:"HUMAN_REVIEW_OWNER" usage:"GitHub login stamped as assignee on every record routed to human_review; empty disables the stamp"`

	// Anthropic-compatible provider routing. Setting AnthropicBaseURL + AnthropicAuthToken
	// routes the claude CLI to an alt-provider (e.g. MiniMax via https://api.minimax.io/anthropic).
	// AnthropicModel drives both the `--model` CLI flag and the ANTHROPIC_MODEL env var seen by
	// the claude subprocess.
	AnthropicBaseURL   string                `required:"false" arg:"anthropic-base-url"   env:"ANTHROPIC_BASE_URL"   usage:"Anthropic-compatible API base URL"`
	AnthropicAuthToken string                `required:"false" arg:"anthropic-auth-token" env:"ANTHROPIC_AUTH_TOKEN" usage:"Bearer token for ANTHROPIC_BASE_URL"                                  display:"length"`
	AnthropicModel     claudelib.ClaudeModel `required:"false" arg:"anthropic-model"      env:"ANTHROPIC_MODEL"      usage:"Model name; also exposed to the claude subprocess as ANTHROPIC_MODEL"                  default:"sonnet"`

	// Alias→model overrides forwarded to the claude subprocess so its spawned sub-agents
	// (which request opus/sonnet/haiku) resolve to a real model. Needed against non-Anthropic
	// endpoints (e.g. DeepSeek/vLLM) where the default aliases 404; empty = unset (no-op on Anthropic).
	AnthropicDefaultOpusModel   string `required:"false" arg:"anthropic-default-opus-model"   env:"ANTHROPIC_DEFAULT_OPUS_MODEL"   usage:"Model the 'opus' alias maps to (forwarded to the claude subprocess)"`
	AnthropicDefaultSonnetModel string `required:"false" arg:"anthropic-default-sonnet-model" env:"ANTHROPIC_DEFAULT_SONNET_MODEL" usage:"Model the 'sonnet' alias maps to (forwarded to the claude subprocess)"`
	AnthropicDefaultHaikuModel  string `required:"false" arg:"anthropic-default-haiku-model"  env:"ANTHROPIC_DEFAULT_HAIKU_MODEL"  usage:"Model the 'haiku' alias maps to (forwarded to the claude subprocess)"`
	AnthropicDefaultFableModel  string `required:"false" arg:"anthropic-default-fable-model"  env:"ANTHROPIC_DEFAULT_FABLE_MODEL"  usage:"Model the 'fable' alias maps to (forwarded to the claude subprocess)"`

	// Repo allowlist — comma-separated host/owner/repo entries; empty means allow-all.
	RepoAllowlist string `required:"false" arg:"repo-allowlist" env:"REPO_ALLOWLIST" usage:"Comma-separated host-qualified repo allowlist (host/owner/repo); empty means allow-all"`

	PushgatewayURL string `required:"false" arg:"pushgateway-url" env:"PUSHGATEWAY_URL" usage:"Prometheus PushGateway URL"          default:"http://pushgateway:9090"`
	TaskType       string `required:"false" arg:"task-type"       env:"TASK_TYPE"       usage:"Task type label for metric grouping" default:"unknown"`

	// Cluster is the cluster label stamped on the github_api_* counters.
	Cluster string `required:"false" arg:"cluster" env:"CLUSTER" usage:"Cluster name stamped on the github_api_* counters' cluster label" default:"nuke"`
}

//nolint:funlen // wires Run from validated config into RunAgent — extracting any chunk hurts readability without reducing complexity. 82 lines, 2 over the 80-line cap.
func (a *application) Run(ctx context.Context, _ libsentry.Client) error {
	registry := prometheus.NewRegistry()
	apiMetrics := githubapimetrics.New(
		registry,
		githubapimetrics.Credential(a.AppID),
		a.Cluster,
	)
	// githubapp.MintIAT mints the installation token through
	// http.DefaultTransport. Wrap it before resolveAuth so the mint is counted
	// on the same counters as every other GitHub call; CountingTransport is
	// idempotent, so the per-client wraps in the factory still count once.
	http.DefaultTransport = apiMetrics.CountingTransport(http.DefaultTransport)
	jobMetrics := libmetrics.NewJobMetrics(registry, libtime.NewCurrentDateTime())
	pusher := push.New(a.PushgatewayURL, libmetrics.BuildJobMetricsName(agentName)).
		Grouping("agent", agentName).
		Grouping("task_type", a.TaskType).
		Collector(registry)
	defer func() {
		// The push is the last thing the pod does, so an unbounded pushgateway
		// call is a pod that outlives its own work: measured 2026-11-10/11, two
		// runs posted their review successfully (a review_id in ## Diagnostics)
		// and were then killed at the 30-minute Job deadline, which the executor
		// records as deadline_exceeded. Bounded here, the push can cost the run
		// at most pushTimeout after its verdict.
		pushCtx, cancel := context.WithTimeout(context.Background(), pushTimeout)
		defer cancel()
		// The pushgateway replaces the group's series on every push, so the
		// previous group's counter values are read back and added to this run's
		// counters first: the pushed value is then cumulative across runs and
		// increase() counts each run instead of reading a flat series. A failed
		// read-back is logged and the run still pushes its own values.
		if err := githubapimetrics.AccumulatePreviousCounters(
			pushCtx, nil, a.PushgatewayURL, a.pushGroupLabels(), apiMetrics,
		); err != nil {
			glog.Warningf("accumulate previous github api counters failed: %v", err)
		}
		if err := pusher.PushContext(pushCtx); err != nil {
			glog.Warningf("prometheus push failed: %v", err)
			return
		}
		glog.V(2).Infof("prometheus push completed")
	}()
	start := libtime.NewCurrentDateTime().Now().Time()
	glog.V(2).Infof("maintainer-agent-pr-reviewer started phase=%s", a.Phase)

	if err := prpkg.ValidateReviewMaxDuration(ctx, a.MaxReviewDuration); err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return err
	}
	glog.V(2).Infof("review max duration=%s", a.MaxReviewDuration)

	if err := prpkg.ValidateReviewChunkConfig(ctx, prpkg.ReviewChunkConfig{
		EngageAdditions: a.ReviewChunkEngageAdditions,
		MaxAdditions:    a.ReviewChunkMaxAdditions,
		MaxFiles:        a.ReviewChunkMaxFiles,
		Concurrency:     a.ReviewChunkConcurrency,
	}); err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return err
	}

	resolvedToken, err := a.resolveAuth(ctx)
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return err
	}

	repoAllowlist, err := prpkg.ParseRepoAllowlist(ctx, a.RepoAllowlist)
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return err
	}
	// Warn on malformed entries; allow-all and wildcard semantics handled by IsAllowed at match time.
	if validationErr := repoallowlist.Validate(ctx, repoAllowlist); validationErr != nil {
		glog.Warningf(
			"REPO_ALLOWLIST contains malformed entries (will be ignored at match time): %v",
			validationErr,
		)
	}
	glog.V(2).Infof("repo-allowlist count=%d", len(repoAllowlist))

	deliverer, cleanup, err := a.createDeliverer(ctx)
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return err
	}
	defer cleanup()

	currentDateTime := libtime.NewCurrentDateTime()
	lockCheck := prpkg.LockCheckConfig{
		URL:     a.LockCheckURL,
		LockID:  a.LockID,
		Secret:  a.LockCheckSecret,
		TaskID:  string(a.TaskID),
		Timeout: libtime.Duration(lockCheckTimeout),
		Now:     currentDateTime,
		Wait:    waitForLockCheckRetry,
		JobDeadline: func() time.Time {
			return start.Add(a.MaxReviewDuration.Duration())
		},
	}
	agent, err := a.dispatchAgent(
		ctx,
		repoAllowlist,
		resolvedToken,
		jobMetrics,
		apiMetrics,
		currentDateTime,
		lockCheck,
	)
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return errors.Wrap(ctx, err, "task type dispatch")
	}
	result, err := factory.RunAgent(ctx, factory.RunConfig{
		ClaudeConfigDir:             a.ClaudeConfigDir,
		AgentDir:                    a.AgentDir,
		Model:                       a.AnthropicModel,
		GHToken:                     resolvedToken,
		AnthropicBaseURL:            a.AnthropicBaseURL,
		AnthropicAuthToken:          a.AnthropicAuthToken,
		AnthropicDefaultOpusModel:   a.AnthropicDefaultOpusModel,
		AnthropicDefaultSonnetModel: a.AnthropicDefaultSonnetModel,
		AnthropicDefaultHaikuModel:  a.AnthropicDefaultHaikuModel,
		AnthropicDefaultFableModel:  a.AnthropicDefaultFableModel,
		ReposPath:                   a.ReposPath,
		WorkPath:                    a.WorkPath,
		ReviewMode:                  a.ReviewMode,
		MaxReviewDuration:           a.MaxReviewDuration,
		PRStatePollInterval:         a.PRStatePollInterval,
		RepoAllowlist:               repoAllowlist,
		AuthSetup: githubauth.NewGhAuthSetupGit(
			resolvedToken,
			github.NewGhExec(apiMetrics),
		),
		Phase:           a.Phase,
		BotLogin:        a.BotLogin,
		TaskContent:     a.TaskContent,
		Deliverer:       deliverer,
		Agent:           agent,
		CurrentDateTime: currentDateTime,
		APIMetrics:      apiMetrics,
		LockCheck:       lockCheck,
	})
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return errors.Wrap(ctx, err, "agent run failed")
	}
	jobMetrics.RecordRun(result.Status)
	jobMetrics.RecordDuration(time.Since(start))
	return agentlib.PrintResult(ctx, result)
}

// agentEnv builds the environment map handed to the factory. It is the only
// channel a step ever sees, so a key missing here is invisible to every test
// that starts from a pre-populated map — which is exactly how
// HUMAN_REVIEW_OWNER was lost: the value existed on the config struct and
// nothing wrote it into this map, so the stamp silently never fired. Extracted
// from dispatchAgent so a test can assert the mapping directly.
func (a *application) agentEnv(resolvedToken string) map[string]string {
	env := map[string]string{}
	if resolvedToken != "" {
		env["GH_TOKEN"] = resolvedToken
	}
	if a.AnthropicBaseURL != "" {
		env["ANTHROPIC_BASE_URL"] = a.AnthropicBaseURL
	}
	if a.AnthropicAuthToken != "" {
		env["ANTHROPIC_AUTH_TOKEN"] = a.AnthropicAuthToken
	}
	if a.AnthropicModel != "" {
		env["ANTHROPIC_MODEL"] = a.AnthropicModel.String()
	}
	if a.AnthropicDefaultOpusModel != "" {
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = a.AnthropicDefaultOpusModel
	}
	if a.AnthropicDefaultSonnetModel != "" {
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = a.AnthropicDefaultSonnetModel
	}
	if a.AnthropicDefaultHaikuModel != "" {
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = a.AnthropicDefaultHaikuModel
	}
	if a.AnthropicDefaultFableModel != "" {
		env["ANTHROPIC_DEFAULT_FABLE_MODEL"] = a.AnthropicDefaultFableModel
	}
	if a.BotLogin != "" {
		env["BOT_GITHUB_LOGIN"] = a.BotLogin
	}
	// The owner reaches the factory through this map and nowhere else: the step
	// only sees env, and Create* stays pure composition. Without this line
	// ResolveHumanReviewOwner always resolves empty and the stamp never fires.
	if a.HumanReviewOwner != "" {
		env[factory.HumanReviewOwnerEnv] = a.HumanReviewOwner
	}
	return env
}

// dispatchAgent builds the correct agent for the configured task type.
// resolvedToken is the GitHub App installation token minted in resolveAuth; it
// is forwarded to the agent subprocess (gh CLI, git credential helper, repo
// manager, and agent provider) — never read from a config input.
func (a *application) dispatchAgent(
	ctx context.Context,
	repoAllowlist []string,
	resolvedToken string,
	jobMetrics libmetrics.JobMetrics,
	apiMetrics githubapimetrics.Metrics,
	currentDateTime libtime.CurrentDateTimeGetter,
	lockCheck prpkg.LockCheckConfig,
) (*agentlib.Agent, error) {
	env := a.agentEnv(resolvedToken)
	repoManager := git.NewRepoManager(git.WorkdirConfig{
		ReposPath: a.ReposPath,
		WorkPath:  a.WorkPath,
	}, resolvedToken)
	// Warn where env is read, not inside the factory: Create* functions stay pure
	// composition (no conditional, no I/O). Either failure disables the stamp, so a
	// record routed to human_review keeps the agent's assignee — which the
	// controller's chokepoint then clears, leaving the record owned by nobody.
	switch {
	case a.HumanReviewOwner == "":
		glog.Warningf(
			"%s is unset: a record routed to human_review keeps the agent's assignee, "+
				"which the controller's chokepoint clears — so the record ends up owned by nobody",
			factory.HumanReviewOwnerEnv,
		)
	case !factory.IsHumanReviewOwnerValid(a.HumanReviewOwner):
		glog.Warningf(
			"%s=%q is not a valid GitHub login (alphanumerics and interior hyphens, "+
				"at most 39 characters): the stamp is disabled, so a record routed to "+
				"human_review ends up owned by nobody",
			factory.HumanReviewOwnerEnv, a.HumanReviewOwner,
		)
	}
	provider := factory.CreateAgentProvider(
		a.ClaudeConfigDir,
		a.AgentDir,
		a.AnthropicModel,
		resolvedToken,
		env,
		repoManager,
		a.ReviewMode,
		repoAllowlist,
		currentDateTime,
		a.MaxReviewDuration,
		prpkg.ReviewChunkConfig{
			EngageAdditions: a.ReviewChunkEngageAdditions,
			MaxAdditions:    a.ReviewChunkMaxAdditions,
			MaxFiles:        a.ReviewChunkMaxFiles,
			Concurrency:     a.ReviewChunkConcurrency,
		},
		a.PRStatePollInterval,
		jobMetrics,
		apiMetrics,
		lockCheck,
	)
	agent, err := provider.Get(ctx, agentlib.TaskType(a.TaskType))
	if err != nil {
		return nil, errors.Wrap(ctx, err, "select agent for task_type")
	}
	return agent, nil
}

// resolveAuth mints a GitHub App installation token and returns it. The token
// is a runtime value (not a config input), so it is returned to the caller
// rather than stored on the argument-parsed application struct — argument/v2
// panics when reflecting over unexported struct fields at startup.
func (a *application) resolveAuth(ctx context.Context) (string, error) {
	hasPEMFile := a.PEMKeyFile != ""
	hasPEMContent := a.PEMKey != ""
	useGitHubApp := a.AppID != 0 && a.InstallationID != 0 && (hasPEMFile || hasPEMContent)
	if !useGitHubApp {
		return "", errors.Errorf(
			ctx,
			"pr-reviewer auth: GitHub App credentials not configured — set APP_ID, INSTALLATION_ID, and PEM_KEY_FILE (or PEM_KEY)",
		)
	}
	var iat string
	var err error
	if hasPEMFile {
		iat, err = githubapp.MintIAT(ctx, githubapp.Config{
			AppID:          a.AppID,
			InstallationID: a.InstallationID,
			PEMPath:        a.PEMKeyFile,
		})
	} else {
		iat, err = githubapp.MintIAT(ctx, githubapp.Config{
			AppID:          a.AppID,
			InstallationID: a.InstallationID,
			PEM:            []byte(a.PEMKey),
		})
	}
	if err != nil {
		return "", errors.Wrap(ctx, err, "mint github app iat")
	}
	glog.V(2).Infof(
		"pr-reviewer auth mode=github-app app_id=%d installation_id=%d",
		a.AppID, a.InstallationID,
	)
	return iat, nil
}

// createDeliverer builds the Kafka result deliverer when TASK_ID is set,
// otherwise returns a noop deliverer (for local-pod debugging without Kafka).
func (a *application) createDeliverer(
	ctx context.Context,
) (agentlib.ResultDeliverer, func(), error) {
	if a.TaskID == "" {
		glog.V(2).Infof("TASK_ID not set, skipping task result publishing")
		return delivery.NewNoopResultDeliverer(), func() {}, nil
	}
	if len(a.KafkaBrokers) == 0 {
		return nil, nil, errors.Errorf(ctx, "KAFKA_BROKERS must be set when TASK_ID is set")
	}
	syncProducer, err := libkafka.NewSyncProducerWithName(ctx, a.KafkaBrokers, "agent-pr-reviewer")
	if err != nil {
		return nil, nil, errors.Wrap(ctx, err, "create kafka sync producer")
	}
	cleanup := func() {
		if err := syncProducer.Close(); err != nil {
			glog.Warningf("close sync producer failed: %v", err)
		}
	}
	currentDateTime := libtime.NewCurrentDateTime()
	deliverer := factory.CreateDeliverer(
		syncProducer,
		a.TaskID,
		a.TopicPrefix,
		a.TaskContent,
		currentDateTime,
	)
	return deliverer, cleanup, nil
}

// pushGroupLabels returns the pushgateway grouping labels of this run's group,
// used to read the previous run's counter values back before the push.
func (a *application) pushGroupLabels() map[string]string {
	return map[string]string{
		"job":       libmetrics.BuildJobMetricsName(agentName),
		"agent":     agentName,
		"task_type": a.TaskType,
	}
}
