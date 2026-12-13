---
sidebar_position: 5
title: Glossary
---

# Glossary

| Term | Meaning |
|---|---|
| Access event | One ledger record: a read (`resolve` or the resource) or a check. |
| Access request | An agent's `request_access` call, waiting for you to allow or decline it. |
| Admin token | Local mode's credential for the web UI and REST API, `stwa_...`, in `admin.token` next to the database. |
| Agent id | The name you approve and grant, such as `claude-code`. Decides which `agent:<id>` entries apply. |
| Binding | A user's link between a hiveD agent and an agent id in their StewarD. |
| Boundary | A hard constraint agents must never break. Never overridden by a stronger scope. |
| Category | `style`, `preference`, `expectation`, `boundary` or `context`. |
| Check | A `check_outcome` call, recorded in the ledger with its outcome, never the result. |
| Client key | An agent's credential, `stwd_...`: `pending`, `approved` or `revoked`. |
| Decision | The answer to a read: `delivered`, `pending` or `denied`. |
| Entry | One statement you author, with a category, scope, optional key and optional typed form. |
| Expectation | An outcome you expect, such as a definition of done. Checkable when typed. |
| Fingerprint | A short form of a client key, such as `879f-16ba-de9c-401a`, to tell keys apart when you approve. |
| Grant | What an approved agent may read: categories, scopes, restricted entries, expiry. |
| Head | The last ledger record's `seq` and `hash`. Keep it elsewhere to detect removed records. |
| Ledger | The append-only hash chain of every read and check. |
| Local mode | One user on one machine, SQLite, loopback only. |
| Owner | Whose data it is: `local` in local mode, one per user in shared mode, plus the org and each team. |
| Proposal | An agent's suggested change, shown as a "suggestion" in the UI. |
| Purpose | Why an agent reads, given with `resolve` and recorded. Self-reported. |
| Resolve | Merging the entries an agent may see into one view, and recording the read. |
| Run token | A token hiveD's Keeper signs for each Run, accepted in place of a key for bound agents. |
| Scope | Where an entry applies: `org`, `team`, `user`, `workspace:<id>`, `agent:<id>`, weakest to strongest. |
| Sensitivity | `public`, `normal` or `restricted`. |
| Shadowed | Entries a stronger-scope entry with the same key replaced in a resolve. |
| Shared mode | One StewarD for an organization, with Postgres and OIDC sign-in. |
| Tightened | Weaker typed boundaries a stricter one replaced in a resolve. |
| Workspace | A context you choose, such as a project, given with `--workspace` or `X-Steward-Workspace`. |
