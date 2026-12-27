---
sidebar_position: 10
title: Bind hiveD agents
---

# Bind hiveD agents

Agents that [hiveD](https://github.com/vibed-project/hiveD) runs can
read a user's profile from a shared StewarD without a StewarD key. For
each Run, hiveD's Keeper signs a run token; StewarD checks it against
the Keeper's public key and the binding a user made. This works in
[shared mode](shared-mode.md) only.

## 1. Trust the hive (operator)

Get the Keeper's key id and Ed25519 public key from the hiveD operator.
`hived-keeper key generate` prints both when the Keeper's signing key
is created:

```
kid: k1
public key: 3b6a27bcceb6a42d62a3a8d02a6f0d73653215771de243a63ac048a18b59da29
```

(Example values.) Add the hive to the StewarD configuration under
`trusted_issuers`, with the hive name hiveD uses:

```yaml
trusted_issuers:
  - hive: acme
    keys:
      - kid: k1
        public_key_hex: 3b6a27bcceb6a42d62a3a8d02a6f0d73653215771de243a63ac048a18b59da29
```

With the Helm chart, the same goes under `trustedIssuers`, with
`publicKeyHex`. A hive can list several keys; to rotate, add the new
key, keep the old one for at least the longest token lifetime, then
remove it. StewarD fetches no keys from hiveD; it uses only what is
configured.

## 2. Bind the agent (each user)

A user who wants a hiveD agent to read their profile opens **Agents**
and fills in **Bind a hiveD agent**, then **Bind**:

| Field | Example | Meaning |
|---|---|---|
| hive | `acme` | a hive from `trusted_issuers` (a list if there are several) |
| colony | `billing` | the hiveD colony |
| hiveD agent | `release-notes` | the hiveD agent |
| agent id here | `hived-release-notes` | the agent id it gets in this user's StewarD |

The binding is approved at once, with the default grant if that agent id
has none yet. Narrow it like any other agent's
([Manage agent access](manage-access.md)). Over the API, with a
signed-in session:

```http
POST /v1/agents/hived
Content-Type: application/json

{"agent_id": "hived-release-notes", "hive": "acme", "colony": "billing", "agent": "release-notes"}
```

A hiveD agent can be bound by one user at a time (409 `conflict`
otherwise). Once that binding is revoked, anyone can bind it again. A
hive that is not in `trusted_issuers` is refused with 400 `invalid`.

## 3. What happens on each Run

The Keeper must send StewarD a token minted for it, with `aud:
steward`. hiveD Keepers send `aud` from hiveD v0.5.0; StewarD
refuses tokens of older Keepers, so upgrade the Keeper to v0.5.0 before
or with StewarD. In hiveD, StewarD is a Tool with the credential
`runToken: {audience: steward}`.

The Run calls `<public_url>/mcp` with `Authorization: Bearer
v4.public.…`. StewarD accepts the token if all of these hold:

- the `kid` in its footer names a configured key of that hive, and the
  signature verifies;
- issuer `hived-keeper`, `use` is `run`, and `hive` matches;
- its audience `aud` is the single value `steward`. A token hiveD minted
  for another service (the Keeper itself, vibeD, mindD, a Tool) is
  refused, and so is a token without `aud`;
- it is not expired and already valid (60 seconds of clock skew
  allowed);
- an approved binding exists for its colony and agent;
- if it names the person the Run acts for, with `onBehalfOf` and
  `onBehalfOfIss`, those equal the bound user's OIDC subject and
  issuer. One of the two without the other is refused.

The read then works like any other agent's: it gets the bound user's
profile under the binding's grant, and the user's ledger records the
client as `hived:<agent>@<version>` with the Run id as session. A token
that fails a check is treated as an unknown credential and gets
nothing.

## Over SPIFFE mTLS

If your platform runs SPIRE, or another SPIFFE implementation, the
operator can require that a hive's Runs reach StewarD only from its
Keeper's workload identity. Add the Keeper's SPIFFE ID to the hive and
turn on the mTLS listener
([configuration](../reference/configuration.md#spiffe-workload-identity)):

```yaml
spiffe:
  trust_domain: example.org
  listen: ":7475"
trusted_issuers:
  - hive: acme
    spiffe_id: spiffe://example.org/hived/acme/keeper
    keys:
      - kid: k1
        public_key_hex: 3b6a27bcceb6a42d62a3a8d02a6f0d73653215771de243a63ac048a18b59da29
```

The Keeper then calls `https://<steward>:7475/mcp` with its X.509-SVID
and the Run's token, as before. Users bind the agent the same way. From
then on that hive's tokens get nothing on the main listener, so move the
Keeper to the new address in the same change. hiveD's Keeper calls
this listener from hiveD v0.5.0, once StewarD's mTLS address is a peer
in its `HIVED_SPIFFE_PEERS_FILE`.

## One user per agent

A binding belongs to one user. From hiveD v0.5.0, a Run that acts for a
person carries `onBehalfOf` and `onBehalfOfIss`: if they name the
binding user, the Run reads that user's profile; if they name someone
else, it gets nothing. A Run without the claim acts for nobody (no
signed-in person started it, and the hiveD agent names no person) and
reads the binding user's profile. So bind a colony agent that works for
many users only if its Runs that act for nobody really act for you.
Several users per hiveD agent are not built.

## mindD

mindD does not read StewarD profiles yet. Its profile lane is specified
but not built in mindD: once it is, it will read your profile the same
way, forwarding the Run's token to StewarD, so the read needs your
binding of that agent and follows its grant, and each read is in your
ledger with the purpose `mindd recall: …`. mindD will not store your
entries, and the rule above will apply: bind a mindD-backed agent
only if it acts for you alone. How mindD maps entries is specified in
[spec/mindd-profile-lane.md](https://github.com/vibed-project/StewarD/blob/main/spec/mindd-profile-lane.md).
