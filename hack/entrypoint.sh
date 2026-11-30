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
# regardless of what the parent process passes down. It is written to the
# system config (/etc/gitconfig) rather than the global one because --global
# resolves $HOME from the child's own environment — the very thing that is not
# measured here — while --system is read for every process unless
# GIT_CONFIG_NOSYSTEM is set. The image sets no USER (root, writable /etc);
# --global is the fallback for a read-only /etc. It is scoped to github.com so
# a git remote on any other host keeps whatever routing it has today. Either
# failure exits non-zero — a silent no-op here is the bug this file removes.
set -eu

if [ -n "${HTTPS_PROXY:-}" ]; then
    git config --system http.https://github.com/.proxy "$HTTPS_PROXY" 2>/dev/null \
        || git config --global http.https://github.com/.proxy "$HTTPS_PROXY"
fi

exec /main "$@"
