---
slug: identity-releases
title: "Five Releases, One Identity: vibeD v0.9.0, hiveD v0.5.0, mindD v0.4.0, routeD v0.1.9 and StewarD 0.3.0"
authors: [vibed-team]
tags: [release]
draft: false
---

Two weeks ago four of the five projects shipped. This time all five do, and for one reason: they now agree on who is calling.

Until now each project checked callers its own way. hiveD signed tokens for its Cells, but a service could not tell a token meant for it from one meant for another service, and tool servers got no credential at all. Nobody could say "this tool call is from Run 42 of Colony acme, acting for Jane" and have every service check it. [ADR-0003](/docs/adr/ADR-0003-identity-across-the-stack) sets one rule for all five: issuers decide, services enforce, and services verify tokens offline. These releases are that rule, built.

<!-- truncate -->

## The common part

Three things now work the same way in every project:

- **Tokens with one audience.** The hiveD Keeper signs a short-lived token per Run, and each token names the one service it is for: `vibed`, `routed`, `mindd`, `steward`, `hived`, or a single tool. Each service checks the signature and the audience itself, with the Keeper's public key, and refuses a token minted for anyone else. A Run that acts for a person carries who that person is (`onBehalfOf`, and the issuer).
- **SPIFFE, as an option.** Services that run next to each other can prove who they are with SPIFFE IDs and mutual TLS, from SPIRE or any Workload API. Certificates rotate without a restart. Cells and sandboxes never get an identity of this kind: they run code nobody has read.
- **A central policy decision point, as an option.** Each project can ask one PDP over the OpenID AuthZEN API before it allows something. The PDP can only narrow: it can deny what a project's own rules allow, never allow what they deny. No answer in time is a denial. Without a PDP configured, nothing changes.

All of it is off by default. Turn on what you need, one project at a time.

## vibeD v0.9.0: jobs, and callers it can check

vibeD can now **run a container image to completion** (`VibedJob`). A job runs once, in its own Pod under the general lane's RuntimeClass, with no inbound traffic. It can get secret environment values that never appear in its spec, reach only the hosts and Services it names, and its logs stay readable after it exits. This is what hiveD's vibeD Executor runs Cells on. See [Jobs](/docs/concepts/jobs).

For identity, vibeD verifies **hiveD Keeper tokens** offline (`auth.hived`). A job a Run creates is owned by the hive and labelled with its Colony and Run, and a Run token sees only its own Run's jobs. The API server can also serve **SPIFFE** callers over mTLS (`auth.spiffe`), and ask a **central PDP** about every app and job action (`authz.pdp`). See [Authentication](/docs/configuration/authentication).

Two more changes you will notice. vibeD keeps checking apps after they are `Ready`, and an app that stopped serving reports `unavailable` with the cause, instead of `running`. And the workerd fast lane now works on a Helm install: four defects kept worker apps from ever serving. Releases also publish the workerd image now.

**Upgrading:** apply the `VibedJob` CRD before you turn on `jobs.enabled`, because `helm upgrade` does not update CRDs. Clients that match an exact list of status values should add `unavailable`. If you set only `workerd.image.repository`, also set its tag. The full list is in the [changelog](https://github.com/vibed-project/vibeD/blob/main/CHANGELOG.md).

## hiveD v0.5.0: Cells on vibeD

The last missing part of hiveD's M2 is here: the **vibeD Executor** (`HIVED_EXECUTOR=vibed`) runs each Cell as a vibeD job, so a Cell gets a sandbox in a cluster instead of a local Docker container. A Cell reaches only the Keeper, mindD and the external hosts a Policy grants it. Egress is now part of a Policy: an agent lists the hosts it needs, and a Policy decides which it gets.

The Keeper is also the issuer for the rest of the stack. Every token it signs has an audience, and a Run that acts for a person says so. Operators can sign in with OIDC (`hived login`), and the person who decides an Approval is recorded with their issuer. A Tool can get a credential the Cell never sees: a Run token for that tool, or a named secret. The Model Gateway can send routeD a Run token instead of a provider key. mindD tokens are confined to the Run's own keys, so one Run can no longer read another Run's checkpoint. SPIFFE and a central PDP are options here too. See the [hiveD docs](/hived/).

**Upgrading:** the vibeD Executor needs vibeD v0.9.0 with jobs on and an egress allowlist; the Keeper refuses to start otherwise. Upgrade the Keeper before or together with StewarD 0.3.0.

## mindD v0.4.0: its biggest release

mindD has not had a release since v0.3.0, and a lot has landed since. The **context plane** is the largest part: `mindd-ingest` pulls documents from a directory, an S3 bucket, a git repository or a push endpoint and stores them with their lineage, and `mindd-context` answers Recall across every memory lane, also over MCP. See [Context](/mindd/ops/context).

For identity: systems other than `mindctl` can mint tokens with their own keys (`auth.issuers`), a token can be bound to one audience, and a token can be confined to keys under a prefix. `Admin/WhoAmI` tells a caller what its own token allows. mindD can serve gRPC and HTTP over mTLS with SPIFFE IDs, and still serve callers without an SVID, such as hiveD Cells, on a token-only port. One security fix: policy rules on a namespace now apply to artifact uploads too; up to v0.3.0 they did not. See the [mindD docs](/mindd/).

## routeD v0.1.9: whose call is this?

routeD can require a **hiveD Run token** on every forwarded request (audience `routed`), verified offline. Each routing decision then records the hive, Colony and Run, and routeD presents its own key to the gateway, not the caller's. A **central PDP** can narrow the model tiers per Run, Colony or person; it can remove tiers, never add one. And the inline ingress can serve over **SPIFFE** mTLS. All three are off by default. See the [routeD docs](/routed/).

## StewarD 0.3.0: run tokens for one audience

StewarD 0.2.0, on December 15, added approval rules: you can let one agent keep its own small preferences up to date without asking you each time, and undo anything it saved that way.

0.3.0 brings encryption at rest in shared mode, with one data key per owner. A user can now be in several teams, and when two teams set the same key, both are delivered and marked as a conflict. SPIFFE and a central PDP are options; the PDP can withhold what a grant allows, and **Who read what** shows what it withheld.

**Breaking:** StewarD now refuses a hiveD Run token unless its audience is exactly `steward`. Keepers before v0.5.0 do not send it, so upgrade hiveD first or together. See the [StewarD docs](/steward/).

## Tested together

Each project tests its own side. A new end-to-end test in vibeD's repository, `testbed/auth-e2e/`, checks that the sides fit: all five projects with an OIDC provider, a central PDP and SPIRE, on Podman or Docker, every night in CI. Among other things, it checks that a token meant for one service is refused by every other. See [Identity end-to-end test](/docs/development/auth-e2e).

The [stack demo](/docs/getting-started/try-the-stack) runs the new releases too. As always, the changelogs have the complete lists, and issues and pull requests are welcome in every repository.
