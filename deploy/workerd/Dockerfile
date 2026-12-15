# workerd image for the fast lane: the unmodified workerd binary from
# Cloudflare's npm package, on a base without a shell. package-lock.json pins
# the version and its integrity hash for every architecture.
#
# Build context MUST be the repo root:
#   podman build -f deploy/workerd/Dockerfile -t workerd:dev .
FROM --platform=$BUILDPLATFORM node:26-bookworm-slim AS fetch
ARG TARGETARCH
WORKDIR /fetch
COPY deploy/workerd/package.json deploy/workerd/package-lock.json ./
# The install scripts only pick the binary for the build machine; npm already
# fetches the one for the target architecture.
RUN arch="${TARGETARCH:-$(dpkg --print-architecture)}" \
 && case "$arch" in \
      amd64) cpu=x64;   pkg=workerd-linux-64 ;; \
      arm64) cpu=arm64; pkg=workerd-linux-arm64 ;; \
      *) echo "workerd has no Linux build for $arch" >&2; exit 1 ;; \
    esac \
 && npm ci --os=linux --cpu="$cpu" --ignore-scripts --no-audit --no-fund \
 && install -D -m 0755 "node_modules/@cloudflare/$pkg/bin/workerd" /out/workerd

# base, not static: workerd needs glibc, and refuses to start without CA
# certificates.
FROM gcr.io/distroless/base-debian12:nonroot
# workerd opens its working directory at startup. The base image's default is
# /home/nonroot, which only uid 65532 may enter; the chart runs as uid 1000.
WORKDIR /
COPY --from=fetch /out/workerd /usr/local/bin/workerd
# workerd is Apache-2.0, like vibeD.
COPY LICENSE /usr/share/licenses/workerd/LICENSE
ENTRYPOINT ["/usr/local/bin/workerd"]
