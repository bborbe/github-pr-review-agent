#!/usr/bin/env bash
# Review one GitHub pull request on this machine, without the task queue.
#
#   review-pr.sh [--post] <https://github.com/OWNER/REPO/pull/N>
#
# Runs planning, execution and ai_review one after the other with cmd/run-task,
# the same code the cluster Job runs. Without --post nothing is written to
# GitHub; the verdict is only in the task file. With --post the review is posted
# as the review bot. A bot review that already exists at the same head commit is
# kept, so a later cluster run does not post a second one.
#
# The GitHub App private key is read from TeamVault for each run. It is passed
# to the run-task process only: it is not printed, not written to disk and not
# forwarded to the claude subprocess, which gets a short-lived installation
# token.
#
# HOME points at a separate directory on purpose: run-task updates the coding
# plugin in $HOME/.claude before every run, which would otherwise change the
# Claude Code setup of the person running this.
set -euo pipefail

usage() {
	echo "usage: $(basename "$0") [--post] <https://github.com/OWNER/REPO/pull/N>" >&2
	exit 2
}

post=false
url=""
for arg in "$@"; do
	case $arg in
	--post) post=true ;;
	-*) usage ;;
	*)
		[ -z "$url" ] || usage
		url=$arg
		;;
	esac
done
[[ $url =~ ^https://github\.com/([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)/pull/([0-9]+)$ ]] || usage
owner=${BASH_REMATCH[1]}
repo=${BASH_REMATCH[2]}
number=${BASH_REMATCH[3]}

# Prod App identity, see docs/github-app-setup.md. IDs are public values.
app_id=${APP_ID:-3798945}
installation_id=${INSTALLATION_ID:-134414316}
pem_teamvault_key=${PEM_TEAMVAULT_KEY:-kLoejw}
allowlist=${REPO_ALLOWLIST:-github.com/bborbe/*,!github.com/bborbe/go-skeleton}
model=${REVIEW_MODEL:-deepseek-v4-flash-max[1m]}
router=${CLAUDE_CODE_ROUTER_URL:-http://127.0.0.1:8788}
coding_version=${CODING_VERSION:-v0.65.7} # keep in step with the Dockerfile

# The review session can read any file of the user who runs this, so only
# repositories of the App's own account are reviewed outside the sandbox.
if [ "$owner" != "bborbe" ]; then
	echo "refused: $owner/$repo is not a bborbe repository" >&2
	exit 1
fi

for tool in claude gh git go jq teamvault-cli uuidgen; do
	command -v "$tool" >/dev/null || {
		echo "missing tool: $tool" >&2
		exit 1
	}
done

module_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
state_dir=${REVIEW_STATE_DIR:-$HOME/.cache/maintainer/pr-reviewer}
review_home=$state_dir/home
mkdir -p "$review_home/.claude" "$state_dir/tasks" "$state_dir/bin" "$state_dir/repos" "$state_dir/work"
chmod 700 "$state_dir" "$review_home"

pr=$(gh pr view "$number" -R "$owner/$repo" --json state,isDraft,title,headRefOid,baseRefName)
state=$(jq -r .state <<<"$pr")
head=$(jq -r .headRefOid <<<"$pr")
base=$(jq -r .baseRefName <<<"$pr")
if [ "$state" != "OPEN" ]; then
	echo "refused: $owner/$repo#$number is $state" >&2
	exit 1
fi
if [ "$post" = true ] && [ "$(jq -r .isDraft <<<"$pr")" = true ]; then
	echo "refused: $owner/$repo#$number is a draft" >&2
	exit 1
fi

task_file=$state_dir/tasks/$owner-$repo-$number-${head:0:8}-$(date -u +%Y%m%dT%H%M%SZ).md
{
	echo '---'
	echo 'assignee: pr-reviewer-agent'
	echo "base_ref: $base"
	echo "clone_url: https://github.com/$owner/$repo.git"
	echo 'phase: planning'
	echo "ref: $head"
	echo 'status: in_progress'
	echo "task_identifier: $(uuidgen | tr '[:upper:]' '[:lower:]')"
	echo 'task_type: pr-review'
	echo "title: $(jq .title <<<"$pr")"
	echo '---'
	echo "# PR Review: $(jq -r .title <<<"$pr")"
	echo
	echo "$url"
} >"$task_file"

echo "pull request: $owner/$repo#$number at $head"
echo "task file:    $task_file"
echo "post:         $post"

binary=$state_dir/bin/run-task
(cd "$module_dir" && go build -mod=mod -o "$binary" ./cmd/run-task)

# Environment of everything that runs with the separate HOME.
review_env=(
	"HOME=$review_home"
	"PATH=$PATH"
	"USER=${USER:-}"
	"TMPDIR=${TMPDIR:-/tmp}"
	"LANG=en_US.UTF-8"
	"GIT_CONFIG_NOSYSTEM=1"
	"GIT_TERMINAL_PROMPT=0"
)

cp "$module_dir/claude-config/settings.json" "$review_home/.claude/settings.json"
# Same content as `gh auth setup-git` writes in the pod: git asks gh, and gh uses
# the installation token from GH_TOKEN. The empty helper drops the keychain.
cat >"$review_home/.gitconfig" <<-EOF
	[credential "https://github.com"]
		helper =
		helper = !$(command -v gh) auth git-credential
EOF
plugins=$(env -i "${review_env[@]}" claude plugin list 2>/dev/null) || plugins=""
if [[ $plugins != *coding* ]]; then
	env -i "${review_env[@]}" claude plugin marketplace add "bborbe/coding@$coding_version"
	env -i "${review_env[@]}" claude plugin install coding
fi

# teamvault-cli prints the file base64-encoded.
pem_key=$(teamvault-cli file "$pem_teamvault_key" --teamvault-timeout=30s 2>/dev/null | base64 -d 2>/dev/null) || true
if [[ $pem_key != *"PRIVATE KEY"* ]]; then
	echo "could not read the GitHub App key $pem_teamvault_key from TeamVault" >&2
	exit 1
fi

field() {
	awk -v key="$1:" '/^---$/ { n++; next } n == 1 && $1 == key { print $2; exit }' "$task_file"
}

skip_post=true
[ "$post" = true ] && skip_post=false

run_phase() {
	# The key is set in a subshell's environment, not on a command line, so it
	# does not show up in the process list.
	(
		# compgen instead of "${!PREFIX_@}": with set -u, bash 3.2 (macOS) aborts
		# on that expansion when no variable matches.
		for name in $(compgen -v ANTHROPIC_) $(compgen -v CLAUDE_); do
			unset "$name"
		done
		export PEM_KEY=$pem_key
		export HOME=$review_home GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 LANG=en_US.UTF-8
		export APP_ID=$app_id INSTALLATION_ID=$installation_id
		export BOT_GITHUB_LOGIN="ben-s-pull-request-reviewer[bot]"
		export REPO_ALLOWLIST=$allowlist REVIEW_MODE=selector
		export CLAUDE_CONFIG_DIR=$review_home/.claude AGENT_DIR=$module_dir/agent
		export REPOS_PATH=$state_dir/repos WORK_PATH=$state_dir/work
		export ANTHROPIC_BASE_URL=$router ANTHROPIC_AUTH_TOKEN=local-router ANTHROPIC_MODEL=$model
		export BRANCH=master SKIP_POST=$skip_post PHASE=$1 TASK_FILE=$task_file
		exec nice -n 10 "$binary" -v=2
	)
}

phase=planning
for _ in 1 2 3; do
	started=$(date +%s)
	log=${task_file%.md}-$phase.log
	echo "phase $phase: started $(date +%T), log: $log"
	rc=0
	run_phase "$phase" >"$log" 2>&1 || rc=$?
	next=$(field phase)
	echo "phase $phase: exit $rc after $(($(date +%s) - started))s, next phase: ${next:-unknown}"
	[ "$rc" = 0 ] || exit "$rc"
	case $next in
	"$phase")
		echo "stopped: phase $phase did not advance" >&2
		exit 1
		;;
	execution | ai_review) phase=$next ;;
	*) break ;;
	esac
done

echo "result: status=$(field status) phase=$(field phase)"
echo "verdict: see ## Review in $task_file"
