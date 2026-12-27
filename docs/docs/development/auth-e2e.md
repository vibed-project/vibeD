---
sidebar_position: 5
title: Identity end-to-end test
---

# Identity and authorization end-to-end test

`testbed/auth-e2e/` checks [ADR-0003](../adr/ADR-0003-identity-across-the-stack.md) across the whole stack: vibeD, hiveD, routeD, mindD and StewarD together, with a real OIDC provider, a central PDP and SPIRE. Each project tests its own side; this suite checks that the sides fit, and that a token or identity meant for one service is refused by every other.

It runs the released images: vibeD 0.9.0, hiveD v0.5.0, routeD v0.1.9, mindD v0.4.0 and StewarD 0.3.0. Set the image variables at the top of `auth.sh` to test other builds.

```bash
testbed/auth-e2e/auth.sh all            # up, every stage, down
testbed/auth-e2e/auth.sh up             # start the stack
testbed/auth-e2e/auth.sh test pdp vibed # run some stages against it
testbed/auth-e2e/auth.sh down           # remove everything it started
```

`DEMO_ENGINE=docker` runs it on Docker instead of Podman. Once the images are local, a full run takes about 5 minutes, of which the kind cluster for vibeD takes two.

## What you need

Podman or Docker with compose, kind, kubectl, helm, jq and curl. On rootless Podman, kind needs `systemd-run` (the script uses it). The first run pulls about 3 GB of images; later runs reuse them.

## What it checks

Every `✓` is a check that can fail, and the run ends non-zero if any does.

| Stage | What it shows |
|---|---|
| `setup` | Operators sign in with OIDC; a person signs in to StewarD and binds a hiveD agent; a second binding of the same agent is refused. |
| `default` | A Run started by Ada acts on her behalf (`onBehalfOf`). StewarD delivers Ada's profile through the Tool Broker's `aud: steward` token. A tool server gets a token for its own audience only, valid for at most 5 minutes. The model never sees a Run token, and routeD logs the Colony. |
| `people` | Bob's Run gets nothing of Ada's, and an operator's Run acts for nobody. Only a hive-wide operator may set `Agent.spec.onBehalfOf`. A person from another Colony is refused, and so is an ID token for another client. |
| `approval` | Ada approves a held tool call with her OIDC token; `ApprovalDecided` names her and her issuer, and a person of another Colony can't decide. |
| `audience` | Real tokens captured on the wire, and forged ones signed with the right key, are refused by every service they weren't made for: wrong audience, unknown key, other hive, expired, wrong use, `onBehalfOf` without an issuer, and `aud` as a list. |
| `secrets` | No Run token, provider key or private key appears in an Event, a Cell's output, its spec or any log. The one credential a Cell holds, its bootstrap token, works once. |
| `mindd` | A Run's mindD token reads its own checkpoint but not another Run's, and can't overwrite it. With `tenant_isolation_required`, mindD refuses to start in a setup that would share one store. |
| `pdp` | hiveD, routeD and StewarD ask one AuthZEN PDP. Each denial is enforced and recorded (`PolicyDenied` naming `pdp:<name>`, `routed_policy_blocked`, `withheld`). An allow-everything PDP can't widen a local Policy. A PDP that is down, slow, returns errors or garbage blocks everything. |
| `vibed` | A second Keeper runs Cells as vibeD jobs with its own tokens (`HIVED_VIBED_AUTH=keeper`). Each job is owned by `hived:e2e`, labelled with the Run, and in the audit trail with Ada. Other Runs, other Colonies and other hives see `404`; an operator can't create jobs; forged tokens get `401`; the PDP can deny `job.create`. |
| `spiffe` | SPIRE issues SVIDs to the Keeper, routeD, StewarD and mindD. A Run goes through every hop over mTLS. An unlisted SPIFFE ID, or no certificate, is refused. The hive's tokens get nothing on StewarD's main listener. Cells reach mindD on its token-only port and hold no SVID. |

## How it is built

- `compose.yaml` runs the stack: the Keeper (local-docker Cells), routeD, mindD, StewarD with Postgres, and test services from `py/`. The test services are a scripted model, an MCP tool server that checks the tokens it gets, an OIDC provider and an AuthZEN PDP whose answers each stage sets. `compose.pdp.yaml`, `compose.vibed.yaml` and `compose.spiffe.yaml` turn on the PDP, the vibeD Keeper and SPIFFE.
- `setup.sh` makes a CA, the Keeper's and mindD's signing keys, and keys that nothing trusts (for forgeries).
- Tokens that travelled are captured with tcpdump in the service's network namespace (`nicolaka/netshoot`), so the checks look at real traffic, not at what a service says it sent.

## Limits

- The OIDC provider and the PDP are test doubles. They implement only what the projects use: authorization code with PKCE, password and device grants, and AuthZEN evaluations.
- vibeD with SPIFFE is not covered. In kind it would need the SPIFFE CSI driver, and vibeD's own tests cover it.
- routeD reaches the PDP over plain HTTP here. Since v0.1.9 it can trust a private CA with `--ca-file`, but the suite does not use that yet. The other services use HTTPS with the test CA.
- Credentials are for testing only. The Keeper holds your container engine's socket.
