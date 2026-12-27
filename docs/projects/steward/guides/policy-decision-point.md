---
sidebar_position: 11
title: Ask a central policy decision point
---

# Ask a central policy decision point

In a [shared StewarD](shared-mode.md), what an agent receives depends on
its approved key and the user's grant. Your organisation may also run a
central authorization service (a **policy decision point**, PDP), such
as OpenFGA, OPA or Cedar behind an AuthZEN endpoint. StewarD can ask it
before an agent receives entries. Then a policy can withhold categories,
for example health notes during an audit, without each user changing
their grants.

The PDP can only withhold. It is asked only about what the user's grant
already allows, and it can never add an entry. If it does not answer,
the agent gets nothing.

This is off by default. Without `pdp` in the configuration, StewarD
calls no authorization service.

## Before you start

- A shared StewarD ([Run shared mode](shared-mode.md)).
- A PDP that speaks the
  [OpenID AuthZEN Authorization API](https://openid.net/specs/authorization-api-1_0.html):
  batch evaluation at `/access/v1/evaluations`, or single evaluation at
  `/access/v1/evaluation`.

## 1. Point StewarD at the PDP

```yaml
pdp:
  url: https://pdp.example.org      # the AuthZEN base URL
  timeout: 500ms                    # default 2s, at most 30s
  token_file: /etc/steward/pdp-token  # optional bearer token
  # cache_ttl: 30s                  # default 0: ask on every read
  # batch: false                    # for a PDP without batch evaluation
```

Restart. The log says it is on:

```
level=INFO msg="policy decision point is on" url=https://pdp.example.org timeout=500ms cache_ttl=0s batch=true
```

## 2. Write policies for what StewarD asks

For each read an agent may receive, StewarD asks once per category and
scope among the entries, in one batch. One of the questions:

```json
{
  "subject": {
    "type": "agent",
    "id": "claude-code",
    "properties": {
      "key_fingerprint": "cada5cf175f7a8bd",
      "owner_id": "user:556222e3679955a6954d62bd071591b0",
      "user": { "iss": "https://idp.example.org", "sub": "ada" }
    }
  },
  "action": { "name": "read" },
  "resource": {
    "type": "steward_entries",
    "id": "context@user",
    "properties": { "category": "context", "scope": "user" }
  }
}
```

The subject holds only what StewarD verified: the agent, its key, and
the user by OIDC issuer and subject. A hiveD agent's subject also has
`hived` with its hive, colony, agent and Run, and over the
[SPIFFE listener](../reference/configuration.md#spiffe-workload-identity)
`spiffe_id`, the Keeper's verified SPIFFE ID. The purpose and the client
name are never sent, because the agent chose them.

To deny, answer `"decision": false`. A reason for the user in
`context.reason_user` ends up in their ledger:

```json
{ "decision": false, "context": { "reason_user": { "en": "Health data stays with HR during the audit." } } }
```

## 3. What the agent and the user see

The agent gets everything else, and learns that something was withheld,
not what:

```json
"access": {
  "decision": "delivered",
  "message": "Delivered under the user's grant. Boundaries are hard constraints. The organization's policy withheld some entries; withheld lists their categories and scopes."
},
"entries": [ "…Never deploy on Fridays.", "…Answer tersely." ],
"withheld": [ { "category": "context", "scope": "user" } ]
```

The user's ledger records which entry versions were withheld, and why.
**Who read what** shows them under *Withheld by your organization's
policy*:

```json
"decision": "delivered",
"withheld": [
  {
    "category": "context",
    "scope": "user",
    "entries": [ { "id": "01MAVXTDSND7Q1A8PF7JQ6SERZ", "version": 1 } ],
    "reason": "Health data stays with HR during the audit."
  }
]
```

## When the PDP says no to boundaries, or does not answer

- **A boundary is denied:** the whole read is `denied`. An agent must
  not work without its boundaries.
- **No answer within `timeout`**, an error status, or an answer that
  does not parse: the read is `denied` and the agent gets nothing.

  ```
  "message": "The organization's policy decision point did not answer, so StewarD shares nothing. Try again later."
  ```

  The log says why:

  ```
  level=WARN msg="policy decision point: nothing delivered" agent_id=claude-code error="policy decision point unavailable: no answer within 500ms"
  ```

So a PDP outage stops agents from reading profiles. That is on purpose:
a policy that stops applying when the PDP is down would not be a policy.

## Good to know

- With `cache_ttl`, answers are reused for that long, so a policy change
  can take that long to apply. Failures are never cached.
- Only reads ask. Suggestions (`propose_update`) and checks
  (`check_outcome`) only name entries the agent already received.
- The PDP learns which agents read which categories of whose profile,
  and when. Run it where that is acceptable.

How it works in detail:
[ADR-0022](https://github.com/vibed-project/StewarD/blob/main/docs/adr/ADR-0022-policy-decision-point.md)
and [spec/access.md](https://github.com/vibed-project/StewarD/blob/main/spec/access.md#policy-decision-point-option-adr-0022).
