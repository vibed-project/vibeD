# vibed-template-static — fast-lane template for pure-static deploys
# (classifier rule 1, refactor.md §5.2). Formerly static-nginx.
#
# Caddy serves /workspace. vibed-agent supervises the Caddy process so the
# same /inject control API works as for language templates: vibeD pushes a
# tarball, the agent extracts into /workspace, then runs the per-template
# entrypoint.sh which exec's Caddy.
#
# Build context MUST be the repo root:
#   podman build -f templates/static/Dockerfile -t vibed-template-static .

# Stage 1: build vibed-agent (cross-compile natively, no QEMU).
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS agent
ARG TARGETOS=linux
ARG TARGETARCH
ENV GOTOOLCHAIN=auto GO111MODULE=on
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -o /vibed-agent ./cmd/vibed-agent

# Stage 2: Caddy + agent. Pinned to a release; Dependabot (docker ecosystem,
# /templates/*) bumps it.
FROM docker.io/library/caddy:2.11.9-alpine

# tini reaps zombies. The agent only supervises its own direct child, so it
# must not be literal PID 1.
#
# The base image's caddy binary carries a permitted-only cap_net_bind_service
# file capability. It is inert here (we listen on 8080, run as UID 1000 and
# the pod drops every capability) and still lets the binary exec, so it is
# left alone: stripping it would copy the 50 MB binary into a new layer.
RUN apk add --no-cache tini

COPY --from=agent /vibed-agent /usr/local/bin/vibed-agent
COPY templates/static/entrypoint.sh /etc/vibed/entrypoint.sh
RUN chmod +x /etc/vibed/entrypoint.sh

# Serve everything under /workspace, fall back to index.html so client-side
# routing works. The site is rewritten by vibed-agent's /inject; Caddy itself
# never writes user data. Validate at build time so a broken config fails the
# build, not the first deploy.
COPY templates/static/Caddyfile /etc/caddy/Caddyfile
RUN caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile

# Workspace is where the agent writes injected source. Pre-create it owned by
# UID 1000, which runs both the agent and Caddy (matching the
# PodSecurityStandards vibeD sets).
RUN mkdir -p /workspace \
 && chown 1000:1000 /workspace \
 && chmod 0755 /workspace

USER 1000
WORKDIR /workspace

ENV VIBED_AGENT_WORKDIR=/workspace \
    VIBED_AGENT_CONTROL_ADDR=:9000 \
    VIBED_AGENT_APP_PORT=8080

# Bring-your-own base-image contract: the language vibeD routes here, plus a
# probe it runs via GET /info to confirm the runtime is actually present.
LABEL dev.vibed.template.language="static" \
      dev.vibed.agent.contract="1"
ENV VIBED_TEMPLATE_LANGUAGE=static \
    VIBED_RUNTIME_PROBE="caddy version"

# 9000: in-cluster control API (never exposed publicly). 8080: Caddy.
EXPOSE 9000 8080

ENTRYPOINT ["tini", "--", "vibed-agent"]
