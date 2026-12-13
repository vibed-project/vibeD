---
sidebar_position: 2
title: Install
---

# Install

StewarD is one binary, `stewardd`, with the web UI built in. There are
no published binaries or images yet, so you build it from the
repository. It runs on Linux and macOS.

## Build the binary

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

Both write `bin/stewardd`. `make build` also stamps the version and
commit into it; a plain `go build` reports `dev`. The web UI is
prebuilt and committed, so neither needs Node.

## Put it on your PATH

```sh
mkdir -p ~/.local/bin
cp bin/stewardd ~/.local/bin/
stewardd version
```

```
stewardd dcf4981 (commit dcf498173eeddda527b30aea9e0e145897b448a5, built 2026-12-13T13:05:08Z)
```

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

For [shared mode](guides/shared-mode.md) on Kubernetes, build the
container image with `make image`; see
[Deploy on Kubernetes](guides/deploy-kubernetes.md).

## Next

Run the [Quickstart](quickstart.md).
