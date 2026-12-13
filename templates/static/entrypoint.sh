#!/bin/sh
# Per-template entrypoint invoked by vibed-agent after the user's source has
# been extracted into /workspace. The agent passes this script path as the
# inject Command for the static template; it exec's Caddy in the foreground so
# the agent supervises a single child.
set -eu

# The root filesystem is read-only in a sandbox pod and /tmp is the writable
# emptyDir. Point Caddy's config and data dirs there (the base image's /config
# and /data are not writable) in case it needs to write anything.
export XDG_CONFIG_HOME=/tmp/caddy/config
export XDG_DATA_HOME=/tmp/caddy/data

exec caddy run --config /etc/caddy/Caddyfile --adapter caddyfile
