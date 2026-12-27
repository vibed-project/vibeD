---
sidebar_position: 3
---

# Access Decisions

Once a request is [authenticated](authentication.md), vibeD decides whether the caller may do what it asks. By default it decides alone, from local state, without calling anything:

- **Apps** belong to the user who deployed them. Only the owner can read, list, redeploy, roll back, suspend, share or delete an app; another user gets "not found" rather than "forbidden", so the app's existence doesn't leak. An admin may redeploy any app.
- **Jobs** belong to the user who created them, and only the owner sees, stops or deletes them.
- **Users, departments and the audit trail** need the admin role.

A central **policy decision point** (PDP) can narrow these decisions.

## A central PDP

Organisations that keep their access policy in one place (OPA, Cedar, OpenFGA behind an AuthZEN gateway, or a commercial PDP) can have vibeD ask it, through the [OpenID AuthZEN Authorization API](https://openid.net/specs/authorization-api-1_0.html):

```yaml
authz:
  pdp:
    url: "https://pdp.example.com"   # vibeD posts to /access/v1/evaluation(s)
    timeout: 1s                      # no answer in time is a denial
    cacheTTL: 0s                     # reuse a decision this long (0: never)
    cacheSize: 10000
    token: "env:PDP_TOKEN"           # bearer token for the PDP; or file:/path
```

In Helm: `authz.pdp.url`, `timeout`, `cacheTTL`, `cacheSize`, and `tokenSecret` (a Secret with the key `token`).

The rules, from [ADR-0003](https://github.com/vibed-project/vibeD/pull/249):

- **It narrows, never widens.** The built-in rules above still apply. The PDP is asked only about what they allow, and it can deny it, but it can't allow anything they deny. A PDP that allows everything changes nothing; one that is misconfigured or compromised can't hand out access.
- **It fails closed.** A PDP that doesn't answer within `timeout`, answers with an error, or answers something vibeD can't read is a denial. The log says so ("the policy decision point did not answer"), and the `error` result is counted.
- **Which actions.** The PDP decides the app actions (`app.get`, `app.list`, `app.deploy`, `app.delete`, `app.rollback`, `app.suspend`, `app.share`) and the job actions (`job.get`, `job.create`, `job.stop`, `job.delete`). User management and the audit trail stay with the admin role.
- **Lists in one call.** Listing apps sends one batch evaluation (`/access/v1/evaluations`) for the caller's own apps, not one request per app.
- **Caching.** With `cacheTTL`, a decision is reused for that long, keyed by the whole request. A revocation in the PDP therefore takes effect within `cacheTTL`. Failures are never cached.
- **Every decision is logged.** Each decision is logged with its action, subject, resource and the PDP's reason (`reason_user`, else `reason_admin`). A denied write (deploy, delete, rollback, suspend, share, job create, stop or delete) is also recorded in the [audit trail](audit-log.md) with that reason. A denied read answers "not found", as for an app the caller doesn't own. The metric `vibed_authz_pdp_decisions_total{action,result}` counts allows, denials and errors.

What vibeD sends for one decision:

```json
{
  "subject":  {"type": "user", "id": "alice@example.com", "properties": {"role": "user"}},
  "action":   {"name": "app.deploy"},
  "resource": {"type": "app", "id": "shop", "properties": {"owner": "alice@example.com", "namespace": "vibed-apps"}},
  "context":  {"service": "vibed"}
}
```

The PDP answers `{"decision": true}` or `{"decision": false, "context": {"reason_user": "…"}}`. Resource properties are `owner`, `namespace`, `department` and `shared_with`, when they are known. For a job, the resource type is `job`.

Without `authz.pdp.url`, vibeD calls no PDP, and nothing on this page except the built-in rules applies.

## Custom authorizers

An out-of-tree Go module can register its own authorizer through `pkg/plugin`. By default, such an authorizer **replaces** the built-in rules: it may grant a teammate access that the owner rule wouldn't. If it implements `Narrows() bool` and returns `true`, it narrows like the PDP instead. A registered authorizer and `authz.pdp` can't be combined; the server refuses to start with both.
