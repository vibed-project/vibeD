---
sidebar_position: 4.5
title: Authentication and the token contract
---

# Authentication and the token contract

hiveD's Keeper is the only issuer of agent credentials in the stack. This
page is the **token contract** that routeD, vibeD, mindD and StewarD verify
against, and the reference for how people and automation authenticate to
the Keeper. It follows the stack-wide decision in vibeD's
[ADR-0003, identity and authorization across the stack](https://github.com/vibed-project/vibeD/pull/249),
and hiveD's own
[ADR-0002](https://github.com/vibed-project/hiveD/blob/main/docs/adr/ADR-0002-identity-and-capability-tokens.md).

Each part says whether it is in a release, on `main`, or planned, with the
hiveD issue that builds it. A verifier should accept what is marked planned
as soon as it can, because the Keeper will start sending it without another
change to this contract.

## Keeper tokens

| Property | Value |
|---|---|
| Format | PASETO `v4.public`, Ed25519 |
| Footer | JSON `{"kid": "<key id>"}`, covered by the signature |
| `iss` | `hived-keeper` |
| `sub` | the operator for an operator token; the Run's id for a bootstrap or Run token |
| `iat`, `nbf`, `exp` | RFC 3339 times. Verifiers allow 60 seconds of clock skew |
| `jti` | random, unique per token |
| `use` | `operator`, `bootstrap` or `run` |
| `aud` | the one service the token is for, see [Audiences](#audiences) |

Custom claims, camelCase, present when the `use` needs them:

| Claim | In | Meaning |
|---|---|---|
| `hive` | every token | the hive (Keeper installation) that issued it |
| `colony` | every bootstrap and Run token; operator tokens for one Colony | the Colony |
| `allColonies` | hive-wide operator tokens | `true`; never together with `colony` |
| `agent`, `agentVersion` | bootstrap and Run tokens | the Agent and version the Run executes |
| `run` | bootstrap and Run tokens | the Run's id (also `sub`) |
| `attempt` | bootstrap and Run tokens | the attempt, from 1; a new Cell for the same Run is a new attempt |
| `session`, `parentRun` | when set | the Run's session, and the Run that spawned it |
| `onBehalfOf` | bootstrap and Run tokens of a Run that acts for a person | the OIDC `sub` of that person |
| `onBehalfOfIss` | with `onBehalfOf`, always | that person's OIDC issuer URL, exactly as in their token's `iss` |

Lifetimes: operator tokens at most 7 days (8 hours by default), bootstrap
tokens at most 15 minutes, Run tokens at most 24 hours. The Keeper issues Run
tokens for one hour and refreshes them on `Heartbeat`.

### Audiences

Since v0.5.0
([#73](https://github.com/vibed-project/hiveD/issues/73)). Every token the
Keeper issues carries `aud`, one value, naming the one service that may
accept it. The Keeper mints one token per service, so a token a tool server
receives is useless against mindD, StewarD or the Keeper itself.

| `aud` | Service |
|---|---|
| `hived` | the Keeper's own APIs: every operator and bootstrap token, and the Run token the Drone holds |
| `routed` | routeD |
| `vibed` | vibeD |
| `steward` | StewarD |
| `mindd` | mindD |
| `tool:<colony>/<tool>` | one Tool, such as `tool:acme/search` |

`<colony>` and `<tool>` are hiveD resource names: lowercase letters, digits,
`-` and `.`, starting and ending with a letter or digit. Other values are
not issued and must be refused.

A Cell only ever holds tokens for `hived`. Tokens for other services are
minted by the Keeper when it calls them on a Run's behalf, and never reach
the Cell.

### What a verifier checks

A service that accepts Run tokens checks, in this order, and refuses the
request on the first failure:

1. The value starts with `v4.public.` and is at most 8 KiB.
2. The footer's `kid` names a key it trusts for this hive. An unknown `kid`
   is a refusal, not a reason to fetch keys on the request path.
3. The signature, with that key.
4. `iss` is `hived-keeper`, `hive` is the configured hive and `use` is
   `run`.
5. `exp` is in the future and `nbf` is not after now, with 60 seconds of
   skew.
6. `aud` is exactly the service's own audience. A token without `aud` is
   refused.
7. `colony`, `run` and `attempt` are present, and `attempt` is at least 1.

The Keeper itself also accepts a token without `aud`, so that operator
tokens issued before the claim keep working until they expire. No other
service needs to.

### On whose behalf

Since v0.5.0
([#63](https://github.com/vibed-project/hiveD/issues/63)). People are
identified everywhere in the stack by the pair `(iss, sub)` from the
deployment's OIDC issuer. A Run that acts for a person carries
`onBehalfOf` (the `sub`) and `onBehalfOfIss` (the `iss`) in every token of
every attempt, always both. Absent means nobody: no person is known for the
Run. It is never a placeholder.

The Keeper decides once, when the Run is created, and stores the result in
`Run.status.onBehalfOf`:

1. A person [signed in with OIDC](#people-and-automation-at-the-keeper)
   who creates the Run: that person.
2. Otherwise the Agent's binding, `Agent.spec.onBehalfOf`, which only a
   hive-wide operator, or the person themselves once signed in, may set.
3. Otherwise nobody: a Run started by an operator token or by automation
   for an unbound Agent.

A child Run started with `spawn_run` gets its parent's value, and nothing
the agent sends can replace or drop it. No request field sets it.

A verifier that keys access by person compares both claims with the
`(iss, sub)` it knows. StewarD does, after its v0.2.0
([StewarD #37](https://github.com/vibed-project/StewarD/pull/37)): a hiveD
Agent can be bound by several people, and a token picks the binding of the
person it names. A token that names nobody gets the Agent's binding only
while it has exactly one, so give Runs of an Agent several people use a
person, by OIDC sign-in or `Agent.spec.onBehalfOf`.

### Run tokens at tool servers

Since v0.5.0
([#72](https://github.com/vibed-project/hiveD/issues/72)). A Tool with
`spec.credential.runToken` makes the Tool Broker send its server
`Authorization: Bearer <Run token>`, minted for each request, valid for 5
minutes, with `aud` the Tool's own `tool:<colony>/<tool>` or a service the
Keeper's configuration allows for that server. A tool server verifies it as
above, with its own audience. See
[Tool credentials](./resources.md#tool-credentials).

### Run tokens at routeD

Since v0.5.0, with `HIVED_MODEL_AUTH=routed`. routeD can
require a Run token on its model API (`--run-token-keys-url`, routeD
ADR-0028), so that only Runs spend model budget and each routing decision
names the hive, Colony and Run. The Model Gateway then sends, on every model
call, `Authorization: Bearer <Run token>` minted for that Run with the
audience `routed`, instead of a provider key. The token lives for the call
timeout plus a minute and never reaches the Cell. routeD does not forward it:
it presents the upstream provider's key itself
(`--upstream-authorization-file`), so `HIVED_MODEL_API_KEY_FILE` must be
unset. Point routeD's `--run-token-keys-url` at the Keeper's
`/.well-known/hived-keys.json`.

### Keeper tokens at vibeD

Since v0.5.0, with `HIVED_VIBED_AUTH=keeper`. The vibeD
Executor then needs no vibeD API key: it presents tokens the Keeper signs
for the audience `vibed`, minted per request and valid for 5 minutes.

| Call | Token |
|---|---|
| Creating a Cell's job | A Run token for that Run and attempt, with its Agent, version and [on whose behalf](#on-whose-behalf) it runs. vibeD owns the job as the hive and labels it with the Colony, Run and attempt from the token. |
| Everything else: capabilities, status, logs, stop, delete and the orphan scan after a restart | An operator token for all of the hive's Colonies, subject `keeper`. A Cell's handle does not name its Run, so these calls cannot use a Run token. |

vibeD must list the hive under `auth.hived.hives`, with the Keeper's public
key or its [key set](#keys) URL, and its `jobs.maxActivePerOwner` counts per
hive. Neither token reaches the Cell, and neither works at the Keeper or at
any other service. The default, `HIVED_VIBED_AUTH=token`, keeps the token in
`HIVED_VIBED_TOKEN_FILE` as before.

## Keys

The Keeper serves the public keys it trusts, without authentication, at
`/.well-known/hived-keys.json`:

```json
{"keys": [{"kid": "k-3f2a9c1d8e7b6a50", "public_key_hex": "a1b2..."}]}
```

The signing key comes first. A `kid` is `k-` followed by the first 8 bytes
of the SHA-256 of the raw 32-byte public key, in hex. Verifiers either fetch
this document (outside the request path, and keep the last good copy) or
are configured with the keys by `kid`, as StewarD is.

Rotation: start the Keeper with the new signing key and list the previous
public key in `HIVED_TRUSTED_KEYS_FILE` for at least the longest token
lifetime, 7 days, so that every token the old key signed has expired before
it goes. Verifiers configured by hand add the new key before the Keeper
switches and drop the old one after.

## mindD tokens

The Keeper also signs a Run's mindD capability token, with a separate key
and `iss: mindd`, because mindD requires that value. The Keeper never
accepts one as its own. Its claims are mindD's: `tenant` (the Colony),
`namespaces` and `ops` as exact lists, `sub` (the Agent), and, since
v0.5.0 ([#66](https://github.com/vibed-project/hiveD/issues/66)),
`key_prefixes` in mindD's object form:

```json
{"kv/hived-state": ["run/<uid>/"], "episodic/hived-transcripts": ["run/<uid>"]}
```

It confines the Run to its own keys and its own transcript session. mindD
enforces it since mindD v0.4.0; v0.3.0 and older ignore it.

Since v0.5.0, the token also carries `aud: mindd`, the token
contract's audience for mindD. mindD v0.4.0 and later check it when its issuer
config sets `audience: mindd` (mindD's
[capability tokens](https://github.com/vibed-project/mindD/blob/main/website/docs/concepts/capabilities.md#audience));
set that, so a token minted for another service is refused. Unset, and in
v0.3.0 and older, mindD ignores `aud`. A Keeper older than v0.5.0
sends no `aud`, which a mindD with `audience: mindd` refuses: upgrade the
Keeper first.

## People and automation at the Keeper

Operator tokens are signed with the Keeper's own key by
`hived-keeper token issue`, so whoever can read that key can issue any token.
They stay the way to authenticate automation. See
[Authentication in the quickstart](./quickstart.md#authentication) for
issuing and using them.

Since v0.5.0
([#74](https://github.com/vibed-project/hiveD/issues/74)): **people sign in
with OIDC.** With `HIVED_OIDC_ISSUER` set, the Keeper also accepts an OIDC ID
token or access token (a JWT) from that one issuer as an operator credential.
It checks:

1. the signature, with the issuer's published key set (RSA, ECDSA or Ed25519;
   never `none` or HMAC), and a `kid` the key set has;
2. `iss` is exactly `HIVED_OIDC_ISSUER`;
3. `aud` contains `HIVED_OIDC_AUDIENCE` (by default `HIVED_OIDC_CLIENT_ID`);
4. `exp`, and `nbf` if present, with the same 60 seconds of clock skew as
   Keeper tokens;
5. `sub` is present, and the Colonies claim (`HIVED_OIDC_COLONIES_CLAIM`,
   default `hived_colonies`) names exactly one Colony, which the person may
   manage, or `*` for every Colony. A string or a list of one both work. A
   token without the claim, or with several Colonies, is refused.

The person is then an operator, as with an operator token for that Colony
or for all of them, and is known by `(iss, sub)`: a Run they create acts
[on their behalf](#on-whose-behalf), and an Approval they decide records
both (`decidedBy`, `decidedByIss`, and `decided_by`, `decided_by_iss` in
`ApprovalDecided`). The Keeper reads the issuer's discovery document the
first time it needs it, so it starts while the issuer is down. Until it can
read it, every OIDC token is refused, and it tries again at most every 10
seconds. Keeper tokens are unaffected. A token shaped like a JWT goes only
to the OIDC check, and a Keeper token only to the Keeper's own, so neither
can be mistaken for the other. Without `HIVED_OIDC_ISSUER`, the default, a
JWT is refused as before and the Keeper makes no call to any issuer.

`hived login` signs in with the OAuth 2.0 device flow, which needs no
browser on the machine running `hived`. The Keeper publishes what it needs
at `/.well-known/hived-login.json`: the issuer, client ID, audience and
scopes. The IdP needs a public client with the device grant, and the
Colonies claim in its tokens. See the [CLI](./cli.md#hived-login).

## Options for platforms that have them

Both are off by default, and the stack runs without them.

- **SPIFFE**, since v0.5.0
  ([#75](https://github.com/vibed-project/hiveD/issues/75)). See
  [SPIFFE workload identity](#spiffe-workload-identity) below.
- **A central PDP**, since v0.5.0
  ([#76](https://github.com/vibed-project/hiveD/issues/76)). See
  [A central PDP](#a-central-pdp) below.

## SPIFFE workload identity

Since v0.5.0. With `HIVED_SPIFFE_TRUST_DOMAIN` set, the
Keeper takes an X.509-SVID and its trust bundle from the SPIFFE Workload API
(SPIRE or another implementation), and follows the rotations the Workload
API sends. SPIFFE IDs have the form
`spiffe://<trust-domain>/<project>/<instance or component>`, and the
Keeper's SVID must be `spiffe://<trust-domain>/hived/<hive>/keeper`, or
`HIVED_SPIFFE_ID`. The Keeper refuses to start if the Workload API gives it
another SVID, or none within 30 seconds.

**Outbound mTLS.** The Keeper's Tool Broker, its Model Gateway and the vibeD
Executor call the endpoints that `HIVED_SPIFFE_PEERS_FILE` lists over mTLS,
presenting the Keeper's SVID. Each listed endpoint admits only servers whose
SPIFFE ID matches one of its `ids`; `*` matches one path segment:

```yaml
peers:
  - endpoints: ["https://steward:8444/mcp"]        # StewarD's SPIFFE listener (spiffe.port)
    ids: ["spiffe://example.org/steward/*"]
  - endpoints: ["https://routed:8443/v1"]          # HIVED_MODEL_BASE_URL
    ids: ["spiffe://example.org/routed/main"]
  - endpoints: ["https://vibed-mtls:8443"]         # HIVED_VIBED_URL
    ids: ["spiffe://example.org/vibed/api"]
```

Endpoints match as in `HIVED_TOOL_ENDPOINTS`, and must use `https`. A
request to a listed host over plain `http` is refused, not sent without
mTLS. Endpoints that are not listed are called as before. The SVID says
which service is calling, not for whom, so requests still carry their
tokens: a Tool's [credential](./resources.md#tool-credentials), the model
provider's key or a [Run token for routeD](#run-tokens-at-routed), the
vibeD token or the Keeper's own tokens for vibeD. On the other side, routeD
and vibeD admit only the SPIFFE IDs in their peer allowlists, so list the
Keeper's there. StewarD goes further: with the hive's
`trustedIssuers[].spiffeID` set, it accepts that hive's Run tokens only over
mTLS from that ID. mindD is not in this file: the Keeper does not call it,
Cells do, with their own token.

**No SVID in a Cell.** A Cell gets no SVID and no Workload API socket: the
agent's code could read them. Its environment is only what the Scheduler
sets, and Cells keep their Run tokens. The Keeper's components present its
SVID for them.

### mindD with SPIFFE

Since v0.5.0. Cells call mindD themselves, with their mindD
token, and hold no SVID. A mindD with SPIFFE refuses every peer without an
SVID on its mTLS ports, so it must also open its token-only port
(`server.spiffe.token_only.grpc_tcp`, mindD v0.4.0 or later, see mindD's
SPIFFE page, "Callers without an SVID"). There mindD serves TLS without
asking for a client certificate, and every call needs a capability token.

Point Cells at that port and tell them how to check mindD's certificate:

```sh
HIVED_MIND_ENDPOINT=https://mindd.mindd.svc:7778
HIVED_MIND_SERVER_ID=spiffe://example.org/mindd   # mindD's own SPIFFE ID
# HIVED_MIND_CA_FILE=/etc/hived/mindd-bundle.pem  # without SPIFFE on the Keeper
```

mindD presents its X.509-SVID, which names no host, so Cells check its
SPIFFE ID instead of the host name, and verify the chain against the trust
bundle. With SPIFFE on the Keeper and no `HIVED_MIND_CA_FILE`, each Cell gets
the Keeper's current bundle for that trust domain when it starts, so a
rotated bundle reaches new Cells. The bundle holds public certificates only.
If mindD serves a certificate for its host name instead
(`token_only.tls`), leave `HIVED_MIND_SERVER_ID` unset and set
`HIVED_MIND_CA_FILE` to the CA that signed it, or neither if a public CA did.

Let Cells reach only the token-only port, for example with a NetworkPolicy,
and leave the mTLS port to the services that hold SVIDs.

**The key set as a SPIFFE bundle.** The Keeper also serves its token keys at
`/.well-known/hived-keys.spiffe.json`, as a SPIFFE bundle: a JWKS document
with `spiffe_sequence` and `spiffe_refresh_hint`, each key an Ed25519 `OKP`
key marked `use: jwt-svid`, because SPIFFE bundle readers ignore any other
use. These keys verify Keeper tokens only, and the Keeper signs no JWT-SVID
with them. Read this document as the Keeper's key set, the same keys as
`/.well-known/hived-keys.json`. Never federate it as a trust domain's
bundle: whoever holds the Keeper's signing key could then make JWT-SVIDs
that peers would accept.

Not covered: the Keeper's own API is not served over mTLS, because Cells and
people reach it without an SVID, and no service calls the Keeper as a peer
yet. For the same reason it accepts no JWT-SVID. Without
`HIVED_SPIFFE_TRUST_DOMAIN`, the default, the Keeper contacts no Workload
API, serves no bundle, and calls every endpoint as before.

## A central PDP

Since v0.5.0, and off unless `HIVED_PDP_URL` is set. hiveD's
run-time access decisions go through one seam, shaped as an
[OpenID AuthZEN](https://openid.net/specs/authorization-api-1_0.html)
request of a subject, an action, a resource and a context. By default the
seam decides with the Run's [Policies](./resources.md#policy) alone, as
before, and makes no network call. With `HIVED_PDP_URL` set, whatever the
Policies allow is then asked of a central PDP:

| Action | Asked when | Resource |
|---|---|---|
| `tool.list` | the Tool Broker offers a Run its tools: one batch for all of them | `{"type":"tool","id":"<colony>/<tool>/<server tool>"}`, with `tool`, `server_tool`, `model_name` and `risk_class` |
| `tool.call` | a Run calls a tool, before anything is recorded or sent | the same |
| `model.call` | a Run calls its model through the Model Gateway | `{"type":"model","id":"<provider>/<name>"}` |

The subject is the Run: `{"type":"run","id":"<colony>/<run>"}` with
`colony`, `run`, `agent`, `agent_version`, `attempt` and, when it has one,
`on_behalf_of` (`iss` and `sub`). One decision goes to
`POST <HIVED_PDP_URL>/access/v1/evaluation`, several to
`/access/v1/evaluations`. The PDP answers `{"decision": true}` or
`{"decision": false}`, optionally with a `context` whose `reason` (a string)
or `reason_admin` (a map of languages) says why. hiveD adds one field:
`"approval_required": true` on an allowed `tool.call` holds the call for an
[Approval](./resources.md#approval-gates), as a Policy's approval rule does.

The PDP **only narrows**:

- It can deny what the Policies allow, or hold it for an Approval.
- It is not asked about anything a Policy denies, so it cannot allow it.
- **No answer is a denial.** That covers no answer within `HIVED_PDP_TIMEOUT` (2 s by default), an error status, a redirect, and anything but a JSON decision.
- A denial is refused like a Policy's. Its `PolicyDenied` Event names the PDP as `policy: pdp:<name>` (`HIVED_PDP_NAME`, by default the URL's host) with its reason. An Approval the PDP asks for has the same name as its `policy`. A Policy's name cannot contain a colon, so the two never mix.
- The Keeper logs every PDP decision, with its subject, action, resource, decision and reason.

`HIVED_PDP_CACHE_TTL` keeps a decision for that long (none by default), so a
revocation at the PDP takes effect within that time. `HIVED_PDP_TOKEN_FILE`
sends a bearer token, never over plain `http` except on loopback. With
[SPIFFE](#spiffe-workload-identity) on, a PDP listed in the peers file is
called over mTLS.

The PDP sees no tool arguments, no model prompts and no tokens. Checks made
when a Run is scheduled or an AgentVersion is applied still use the Policies
alone.

