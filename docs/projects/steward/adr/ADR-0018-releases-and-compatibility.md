# ADR-0018: Releases and compatibility in 0.x

## Status
Accepted (2026-12-13). Decisions D31 and D32 of the M6 plan.

## Context
StewarD had no releases: users built a commit from source, and nothing
said which parts could change between two commits. A first release
(`v0.1.0`) needs both a way to publish and a statement of what an
upgrade may break.

Some data lives longer than any binary: a user's ledger is meant to
verify years later, and an export may be imported by a much later
version. Agents are configured once against the MCP tools and rarely
revisited. Other surfaces (the REST API, Helm values, the web UI) are
still young and used mainly by the UI and by operators who read the
CHANGELOG.

## Decision
- **Versions.** Releases are tagged `vMAJOR.MINOR.PATCH` on `main` and
  follow Semantic Versioning. While the major is 0, a minor release may
  change what is listed as changeable below; a patch release only
  fixes bugs and security issues. Only the newest 0.x release gets
  fixes.
- **Stable within 0.x.** Changing one of these needs a new ADR, and
  where a format is involved, a new format name that is read alongside
  the old one:
  - the export format `steward-export/1`
    ([spec/export.md](https://github.com/vibed-project/StewarD/blob/main/spec/export.md)):
    every later 0.x version imports and verifies a `/1` file;
  - the ledger hash rule
    ([spec/ledger.md](https://github.com/vibed-project/StewarD/blob/main/spec/ledger.md)):
    a chain written by any earlier version still verifies; new event
    fields are left out of the canonical form when absent, as for M1
    records;
  - the MCP tools and resource
    ([spec/mcp.md](https://github.com/vibed-project/StewarD/blob/main/spec/mcp.md)):
    names, inputs and the fields of the resolved view may gain
    additions, never lose or change meaning;
  - the database: any 0.x database opens with any later 0.x binary.
    Migrations run on open, only go forward, and an upgrade never needs
    an export and import.
- **An older binary refuses a newer database.** It stops with an error
  naming both schema versions rather than write under the older
  schema's assumptions. Going back means restoring the backup taken
  before the upgrade.
- **May change in a 0.x minor release, with a CHANGELOG note:** the
  REST API (`spec/openapi.yaml` stays a draft), `steward.yaml` keys,
  Helm values, CLI text output (exit codes and `--json` fields only
  gain additions), and the web UI.
- **How a release is made.**
  - The CHANGELOG's section for the version is written in a pull
    request and merged first.
  - A maintainer pushes the tag. Publishing is outward-facing and
    cannot be taken back, so nothing publishes automatically on merge.
  - The release workflow builds `stewardd` for linux and darwin
    (amd64, arm64) with the Makefile, publishes them with SHA-256
    checksums on the GitHub release, and pushes the image to
    `ghcr.io/vibed-project/stewardd` with an SBOM, signed with cosign
    keyless (GitHub OIDC). The Helm chart's `appVersion` follows the
    tag.
  - No other registries or package managers (Homebrew, npm, PyPI, the
    MCP registry) until a separate decision.

## Options considered
- *No promise until 1.0.* Simplest, but a user cannot tell whether an
  upgrade loses their ledger's verifiability or their export, which is
  what StewarD is for.
- *Start at 1.0.* Would freeze the REST API and Helm values before
  anyone but the UI and one chart use them.
- *Calendar versions.* Say when, not what breaks; the CHANGELOG would
  have to carry all of it.
- *goreleaser.* Handles binaries, checksums and images in one tool, but
  duplicates the Makefile's build flags and adds a tool to keep
  current. The Makefile already cross-compiles in podman.
- *Publish on every merge to main.* Fast, but every merge would put an
  image and binaries in front of users without a maintainer deciding
  it is a release.

## Consequences
- A change to a stable surface is visible in review: it touches
  `spec/export.md`, `spec/ledger.md` or `spec/mcp.md`, and needs an ADR.
- Tests guard the promises that can be tested: M1 record hashes still
  verify, upgrades from earlier schemas keep their data, and a newer
  schema is refused.
- Downgrades are not supported; the upgrade guide says to back up
  first.
