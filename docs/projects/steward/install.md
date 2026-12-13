---
sidebar_position: 2
title: Install
---

# Install

StewarD is one binary, `stewardd`, with the web UI built in. It runs on
Linux and macOS, on amd64 and arm64.

## Download a release

Each [release](https://github.com/vibed-project/StewarD/releases) has an
archive per platform and a `SHA256SUMS` file. Download yours, check it
and put `stewardd` on your `PATH`:

```sh
VERSION=0.1.0
OS=$(uname -s | tr A-Z a-z)                              # linux or darwin
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/') # amd64 or arm64
NAME=stewardd_${VERSION}_${OS}_${ARCH}
BASE=https://github.com/vibed-project/StewarD/releases/download/v${VERSION}

curl -fLO "${BASE}/${NAME}.tar.gz"
curl -fLO "${BASE}/SHA256SUMS"
grep " ${NAME}.tar.gz\$" SHA256SUMS | sha256sum -c -     # macOS: shasum -a 256 -c -

tar -xzf "${NAME}.tar.gz"
mkdir -p ~/.local/bin
cp "${NAME}/stewardd" ~/.local/bin/
stewardd version
```

```
stewardd_0.1.0_linux_amd64.tar.gz: OK
stewardd v0.1.0 (commit …, built …)
```

From 0.1.1 on, `SHA256SUMS` is also signed by the repository's release
workflow, so you can check that the checksums themselves are genuine
with [cosign](https://docs.sigstore.dev/) before trusting them:

```sh
curl -fLO "${BASE}/SHA256SUMS.sigstore.json"
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp '^https://github.com/vibed-project/StewarD/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Release tags are signed with a maintainer's GPG key; the keys are in
[`.github/release-signers.asc`](https://github.com/vibed-project/StewarD/blob/main/.github/release-signers.asc).
In a clone, after importing them, `git verify-tag v<version>` checks a
tag. 0.1.0 predates this: its image is signed, its tag and checksums
are not.

If you download the archive with a browser on macOS, Gatekeeper blocks
the unsigned binary; allow it with
`xattr -d com.apple.quarantine ~/.local/bin/stewardd`.

To upgrade, download the newer release the same way, after a backup
(see [Data, backups and upgrades](operations/data.md#upgrade)).

## Build from source

With [podman](https://podman.io/) (no Go toolchain needed on your
machine; the build runs in a `golang:1.26` container):

```sh
git clone https://github.com/vibed-project/StewarD.git
cd StewarD
make build
```

With Go 1.26 installed on your machine instead:

```sh
go build -o bin/stewardd ./cmd/stewardd
```

Both write `bin/stewardd`; copy it to `~/.local/bin/` as above.
`make build` also stamps the version and commit into it; a plain
`go build` reports `dev`. The web UI is prebuilt and committed, so
neither needs Node.

## Your PATH

MCP clients start `stewardd` themselves, so it must be on the `PATH`
they see. Desktop apps often do not inherit your shell's `PATH`; give
them the full path (see [Connect MCP clients](guides/connect-clients.md)).

## Where StewarD keeps its files

Nothing is written until you first run `stewardd serve` or
`stewardd mcp`. Then, readable by you only:

| What | Linux | macOS |
|---|---|---|
| Database | `$XDG_DATA_HOME/steward/steward.db`, or `~/.local/share/steward/steward.db` | `~/Library/Application Support/steward/steward.db` |
| Admin token for the UI and REST API | `admin.token` next to the database | same |
| Client keys of stdio agents | `$XDG_CONFIG_HOME/steward/keys/<agent>.key`, or `~/.config/steward/keys/` | `~/Library/Application Support/steward/keys/` |

`XDG_DATA_HOME` and `XDG_CONFIG_HOME` are honoured on macOS too. Every
command takes `--db PATH` to use another database. See
[Configuration and environment](reference/configuration.md).

## Container image

For [shared mode](guides/shared-mode.md), each release publishes
`ghcr.io/vibed-project/stewardd:<version>` for linux/amd64 and
linux/arm64, signed with [cosign](https://docs.sigstore.dev/) by the
release workflow. To check the signature:

```sh
cosign verify ghcr.io/vibed-project/stewardd:0.1.0 \
  --certificate-identity-regexp '^https://github.com/vibed-project/StewarD/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The Helm chart uses this image by default; see
[Deploy on Kubernetes](guides/deploy-kubernetes.md). `make image`
builds it from source.

## Next

Run the [Quickstart](quickstart.md).
