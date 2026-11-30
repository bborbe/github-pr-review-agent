#!/bin/sh
# Point git at the sandbox egress proxy before the agent starts.
#
# A sandbox namespace admits egress only through its egress proxy, so a git
# child that connects directly is rejected in ~1 ms ("Failed to connect to
# github.com:443 after 1 ms"). The `claude` CLI spawns `git` for
# `plugin marketplace update` with an environment that does not carry
# HTTPS_PROXY, so the per-run refresh of the `coding` plugin failed and every
# review ran against the plugin baked into the image at build time — silently.
#
# A git *config* proxy is env-independent: it applies to every git child
# regardless of what the parent process passes down. Both scopes are written,
# because each can be inert on its own: --system is ignored when
# GIT_CONFIG_NOSYSTEM is set, and --global lands in whatever $HOME the child
# resolves — which is the unmeasured part of the spawn environment. Writing
# both costs nothing and needs no measurement of either. The value is scoped to
# github.com so a git remote on any other host keeps whatever routing it has
# today. If neither write takes effect the container exits rather than starting
# with the proxy silently unset — that silence is the bug this file removes.
set -eu

GIT_PROXY_KEY="http.https://github.com/.proxy"

if [ -n "${HTTPS_PROXY:-}" ]; then
    git config --system "$GIT_PROXY_KEY" "$HTTPS_PROXY" 2>/dev/null || true
    git config --global "$GIT_PROXY_KEY" "$HTTPS_PROXY" 2>/dev/null || true
    if [ -z "$(git config --get "$GIT_PROXY_KEY" 2>/dev/null || true)" ]; then
        echo "entrypoint: could not persist the git proxy config" >&2
        exit 1
    fi
fi

exec /main "$@"
