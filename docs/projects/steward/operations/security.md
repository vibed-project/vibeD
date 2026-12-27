---
sidebar_position: 1
title: Security and threat model
---

# Security and threat model

What StewarD protects, and what it does not: first in local mode, then
in [shared mode](#shared-mode). To report a vulnerability, see
[SECURITY.md](https://github.com/vibed-project/StewarD/blob/main/SECURITY.md).

## Local mode

### What it protects

| Threat | Protection |
|---|---|
| A new MCP client silently reads your profile | It gets nothing until you approve its key; every attempt is in the ledger |
| A client claims to be an agent you approved | Access follows the key, not the name; a key used under another agent id is refused |
| An approved agent keeps reading after you change your mind | Revoking a grant, key or agent applies to the next read, also in a running client |
| An agent reads more than you meant | Grants limit categories and scopes; restricted entries need an explicit grant |
| An agent approves itself over the REST API | Every `/v1` call needs the admin token |
| An agent approves itself with the CLI | `agents approve` and `agents add` refuse without a terminal and need the fingerprint or agent id typed |
| A web page in your browser calls StewarD | Loopback-only Host check (DNS rebinding) and cross-origin protection on the API, MCP and UI |
| Someone edits or removes ledger records | The hash chain detects it; keep the head hash elsewhere to detect removal of the newest records ([Verify the ledger](../guides/verify-ledger.md)) |
| An agent rewrites your profile | Agents can only suggest changes; nothing is written until you approve, or an approval rule you set approves it. Approved entries are marked with the proposing agent |
| An agent writes more through an approval rule than you meant | A rule covers one agent and only new or changed `style`, `preference`, `context` or `expectation` entries that are not restricted, by default only in the agent's own scope, at most its daily number in 24 hours, and never boundaries or deletes. Each change is marked, and Undo puts the entry back ([Approval rules](../guides/approval-rules.md#what-a-rule-cannot-do)) |
| An agent creates an approval rule for itself | `rules add` refuses without a terminal and needs the agent id typed; the REST API needs the admin token |
| An agent learns about entries it may not read through proposals or checks | Both only accept entries the agent's grant covers; refusals look the same as for entries that do not exist |
| Agent results end up in the ledger | `check_outcome` records only the outcome and error count, never the result |
| Key or token in the database leaks | Only SHA-256 hashes of client keys are stored; the admin token lives in its own 0600 file |

### What it does not protect

Local mode runs as your OS user, and so do your agents. Code running as
you can:

- read the key files, the admin token and the database file directly;
- start `stewardd` with any key file it can read;
- drive a pseudo-terminal to answer the CLI's prompts.

So the protections above stop accidental, careless or overly helpful
agents, not malicious code running as you. For real separation, run
agents as a different OS user, in a sandbox without access to your
StewarD files, or connect them to a shared StewarD
([shared mode](../guides/shared-mode.md)), where people sign in through OIDC and
agents use keys issued per user or hiveD run tokens.

**Approval rules trust the agent.** A rule saves what the agent
suggests, and what an agent suggests can be steered by content it read:
a web page, a file, an issue (prompt injection). Within the rule's
limits, that content can then write into your profile, and with the
`user` scope into what all your agents read. Keep rules to the agent's
own scope, set an expiry, and check **Approved by your rules** in the
web UI. StewarD does not inspect what a suggestion says.

Two practical consequences:

- **Key files are credentials.** Do not copy them between machines or
  commit them. Give each client install its own `--key-file` if you use
  the same agent id more than once.
- **The `stewardd ui` link logs you in.** Do not paste it anywhere. To
  rotate the admin token, delete `admin.token` next to the database and
  restart `serve`.

### What StewarD records

The ledger records every read, including refused ones: agent id, the
client name and session the client reported, purpose, time, decision,
the key and grant used, and the ids and versions of the entries
delivered. It never contains entry text. Client names and purposes are
self-reported and shown for information only.

Local mode makes no outbound network calls and sends no telemetry.

## Shared mode

In shared mode StewarD runs as a service, and agents run elsewhere, as
other people or other machines. People sign in through your OIDC
provider; agents present a key a user issued, or a hiveD run token.

### What it protects

| Threat | Protection |
|---|---|
| A user, or their agent, reads another user's profile, agents or ledger | Every request acts for one owner, taken from the session or the key; no route takes an owner id. Another user's key id answers 404 |
| An admin approves suggestions into users' profiles | Approval rules belong to one user, who creates them in their own session; there are no org or team rules, and a rule only applies to that user's own entries |
| A user's agent reads another team's entries | A resolve reads the user's own entries, the org's and the user's own team's only |
| A member changes org or team entries | Writing org entries needs the org admin role; writing a team's entries needs that team's admin role. Roles come from the provider's groups |
| An agent uses its key on the REST API, issues keys or approves itself | `/v1` takes only a session cookie; a client key is accepted at `/mcp` only. Keys are issued by a signed-in user, and nothing registers itself |
| A departed or blocked user keeps access | An org admin can disable them: their sessions end at once, sign-in is refused, and their agents get nothing. `allowed_groups` limits who may sign in at all |
| Login is forged or replayed | Authorization code flow with PKCE, a one-time `state` and a `nonce`; the ID token's issuer, audience, expiry and signature are checked |
| A session cookie is stolen by a web page or sent over plain HTTP | `Secure`, `HttpOnly`, `SameSite=Lax`; cross-origin protection on state-changing requests; https only, except on localhost |
| DNS rebinding or a forged Host header | Every request must address `public_url`'s host (403 `forbidden_host`) |
| A forged or replayed hiveD token | Signature by a configured Keeper key for that hive, issuer, `use`, expiry with 60 s skew, and an approved binding. `onBehalfOf` and `onBehalfOfIss` must name the bound user, by subject and issuer |
| A hiveD token minted for another service is replayed here | `aud` must be exactly `steward`: a token for the Keeper, vibeD, mindD, routeD or a Tool, or one without `aud`, is refused, so a tool server that receives a Run token cannot read profiles with it |
| A stolen hiveD token used from another machine | Optional: with [SPIFFE](../reference/configuration.md#spiffe-workload-identity) and the hive's `spiffe_id`, its tokens are accepted only over mTLS from the Keeper's SVID; any other peer fails the handshake |
| A database dump leaks credentials | Client keys, session ids and login states are stored as SHA-256 hashes only. The database URL and client secret come from files or environment, and are never logged |
| A database dump or backup reveals what people wrote | With a master key configured, entries, suggestions and agents' reasons are stored encrypted (AES-256-GCM), each bound to its owner and record. Changed or swapped content fails the read |
| An agent reads what the organisation's policy forbids, although the user's grant allows it | Optional: a [policy decision point](../guides/policy-decision-point.md) is asked before each delivery. It can only withhold; a boundary it denies, or no answer in time, delivers nothing. Each withheld group is in the user's ledger |
| Someone edits a user's ledger | Each user's ledger is its own hash chain; `/v1/ledger/verify` checks it |
| A bug or a stray request deletes ledger records or grants | Database triggers refuse every delete, except inside the erase function for the one account being erased. Erasing needs the owner id in the request body, and an admin can erase only a disabled user |

The isolation between two users, and between their teams, is tested end
to end against Postgres (`make test-e2e`).

### What it does not protect

- **The operator sees everything.** Whoever runs the StewarD process or
  holds its master key can read every profile and ledger. Without
  [encryption at rest](../guides/encryption-at-rest.md),
  which is off by default, so can whoever gets the database or a backup.
  With it, the database alone still shows categories, keys such as
  `tone`, names and the ledger.
- **The OIDC provider decides who is who.** Anyone the provider signs in
  (and `allowed_groups` admits) gets a profile; whoever controls group
  membership controls the admin roles.
- **Roles are read at sign-in.** A user removed from an admin group keeps
  the role until their session ends (at most 12 hours). Disable the user
  to end it at once.
- **Unknown keys leave no record.** A read with no key or an unknown key
  is refused, but no user's ledger records it, because it belongs to no
  user.
- **SPIFFE checks the service, not the Run.** The mTLS listener admits
  only the configured Keepers, but the run token still decides which
  Run and user a read is for. It is off by default; without it, a
  stolen run token works until it expires, from anywhere that reaches
  StewarD.
- **A policy decision point sees who reads what.** With `pdp`, it learns
  for every read which agent reads which categories of whose profile
  (by OIDC subject), but never the content. Its outage stops every
  agent's reads, and with `cache_ttl` a policy change applies only after
  that time. It is not asked for suggestions or checks.
- **A hiveD agent without `onBehalfOf` acts for its binding.** hiveD
  sends the claim from v0.5.0 when a Run acts for a person; a Run that
  acts for nobody still reads the binding user's profile.
- **An org admin can erase a disabled user's data.** Disabling and
  erasing are two steps, but both are the org admin's call. The
  `erasures` table keeps who did it.
- **Approval rules trust the agent**, as in local mode: content an
  agent read can steer what a user's rule saves into their profile.
- **StewarD does not enforce anything**, as in local mode: agents
  receive boundaries and expectations and decide what to do with them.

Shared mode connects only to its database and the configured OIDC
provider. hiveD keys are configured, not fetched. It sends no telemetry.
