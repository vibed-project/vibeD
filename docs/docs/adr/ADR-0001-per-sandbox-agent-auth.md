---
sidebar_position: 1
---

# ADR-0001: Per-sandbox, audience-bound auth for controller → agent calls

- Status: Accepted (2026-11-29)
- Target: v0.7.0
- Related: [GHSA-68h4-xcp6-5j3v](https://github.com/vibed-project/vibeD/security/advisories/GHSA-68h4-xcp6-5j3v), v0.6.1 token-file fix

## Context

The controller talks to `vibed-agent` inside every sandbox: it injects the
source, and the template validator calls `/info`. Until v0.7 the protected
calls carried **one bearer token shared by the whole fleet**, from the Helm
Secret `<release>-agent-token`.

v0.6.1 delivers that token as a file, which the agent reads once and deletes,
and makes the agent non-dumpable. But the token still exists inside every
sandbox for a short window, and it works against **every other** sandbox. Any
future way for user code to read it (a new `/proc` path, a kernel bug, a debug
endpoint) would let one compromised app control all apps. GHSA-68h4 was
exactly that class of bug, and its first fix was bypassed. We want a design
where a compromised sandbox holds **nothing that works anywhere else**, so the
whole class goes away instead of one instance at a time.

Constraints:

- Sandboxes come from a **warm pool**. They boot before anyone knows which app
  they will serve, so nothing app-specific can be baked in at boot.
- It must work air-gapped and without a service mesh.
- Secret backends (Vault, OpenBao, KMS) are available through `scheme:ref`
  resolution.

## Decision drivers

1. Nothing secret inside any sandbox, ever.
2. A credential captured from, or replayed to, sandbox A is useless against B.
3. Compatible with warm pools (no race to deliver a secret per claim).
4. No new mandatory infrastructure (mesh, SPIRE).
5. Rollout without a flag day.

## Options

### 1. Asymmetric, audience-bound, short-lived tokens (chosen)

The controller holds an Ed25519 private key and mints a compact JWS (EdDSA)
for each call:

| Claim | Value |
|---|---|
| `iss` | `vibed-controller` |
| `aud` | the target pod's UID |
| `act` | `inject` \| `status` \| `logs` \| `stop` (workerd: `deploy` \| `remove`) |
| `exp` | at most 60 s after `iat` |
| `jti` | random 128-bit, for the replay cache |
| `kid` (header) | derived from the public key |

Sandboxes get **only the public keys**, from a ConfigMap the controller
publishes. A public key grants nothing. The agent learns its own UID through
the downward API. It rejects a token whose `aud` isn't its own UID, whose
`act` doesn't match the endpoint, that has expired, or whose `jti` it has
already seen.

- Good:
  - nothing secret in sandboxes;
  - tokens are per target, per action and short-lived;
  - fully compatible with warm pools;
  - no new infrastructure;
  - the private key can come from any secret scheme.
- Bad:
  - key management (rotation, kid);
  - the agent needs a roughly correct clock (±30 s skew allowed);
  - a small verify path is added to the agent.

### 2. Per-sandbox random tokens delivered at claim time

- Good: a simple symmetric check.
- Bad:
  - a secret still lives in the sandbox, just scoped to one sandbox;
  - delivering it after the claim races warm-pool readiness and needs an
    authenticated bootstrap channel, which is the same problem again.

### 3. mTLS with SPIFFE/SPIRE or Kubernetes Pod Certificates

- Good: an industry standard; mutual; rotates automatically.
- Bad:
  - mandatory extra infrastructure, or a beta API that not every supported
    cluster has;
  - the workload certificate lives in the sandbox, where user code can read
    it, unless split into a supervisor, which vibeD doesn't have.

### 4. Projected ServiceAccount tokens, verified by the agent

- Good: no vibeD-managed keys.
- Bad:
  - the agent needs to reach the API server or a JWKS mirror, which conflicts
    with default-deny sandbox networking;
  - the token isn't bound to the target sandbox, so it can be replayed to
    another one within its lifetime.

## Decision

Option 1. Option 3 stays possible later as an alternative signer.

Two refinements came out of implementing it:

- **The audience is the pod UID, not a label.** Warm-pool pods start before
  they're claimed, and labels such as `sandbox-name-hash` describe the
  sandbox, not a pod incarnation. `metadata.uid` is set before any container
  starts, never changes and is never reused. The controller resolves a target
  IP to its pod through a cached field index, so no API call is made per
  request. It also checks that the pod belongs to the app's Sandbox, and it
  sends nothing if the IP doesn't resolve to exactly one live pod.
- **The scheme is chosen per pod, and new pods accept only the new tokens.**
  "Agents accept either" would leave the shared token copied into new pods.
  Instead, new pod templates start the agent with `VIBED_AGENT_AUTH=jwt`, and
  the controller reads that from the cached pod's **spec**. A pod spec can't
  change after creation, and the workload has no API access. The controller
  sends jwt pods per-pod tokens and older pods the shared token. It **never**
  sends the shared token to a jwt pod, not even after a 401. Every pod created
  after the upgrade is protected immediately.

  The chart also sets the annotation `vibed.dev/agent-auth: jwt-v1`, but only
  for people and tooling. An upgrade test showed that agent-sandbox copies the
  template's current annotations onto a pod it recreates from an older
  Sandbox spec. A legacy agent then carries the annotation, so the
  annotation can't be what the controller decides on.

## Design notes

- `internal/sandboxauth`:
  - `Signer.Mint(aud, act, ttl)` and `Verifier.Verify(token, act)`;
  - standard library only, with strict parsing (a fixed alg and claim set, no
    unknown fields, strict base64, a size cap);
  - a bounded replay cache that fails closed.
- **Agent** (`VIBED_AGENT_AUTH=jwt`):
  - every protected endpoint requires its own action;
  - public keys are re-read on an unknown kid, rate-limited;
  - with no keys it fails closed.
- **Controller** (`--agent-signing-key`, `--agent-signing-key-next`):
  - signs with the current key;
  - publishes current and next public keys to `vibed-agent-pubkeys` in the
    sandbox namespace (and in the workerd namespace when the loaders use
    tokens);
  - counts calls that still use the shared token in
    `vibed_agent_auth_legacy_total`.
- **Helm** generates the key once and keeps it; you can bring your own as a
  Secret or a `scheme:ref`.
- **Defense in depth:** a NetworkPolicy lets only the controller reach `:9000`.
- **workerd loaders** use the same scheme, with
  `aud = workerd/<namespace>/<pod>`. StatefulSet names are stable.

## Consequences

- Good:
  - removes the "fleet token leak" class;
  - a compromised sandbox is contained to itself;
  - the readiness probe (`/healthz`) and the validator (`/info`) carry no
    credential at all.
- Bad:
  - one more key to operate;
  - clock skew is a new failure mode, so the error message names it.
- Transition: the shared token remains for pods created before the upgrade,
  until `vibed_agent_auth_legacy_total` stops increasing. A later minor
  release removes legacy mode.

## Reversibility

Reversible while legacy mode exists: set `agentAuth.mode: legacy`. One-way
once legacy mode is removed.
