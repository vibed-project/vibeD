# ADR-0011: Agent proposals

## Status
Accepted (2026-11-29).

## Context
The brief: "An agent may suggest a new or changed entry. It stays pending
until the user approves, edits or rejects it. Approved proposals keep
their provenance." The M3 done criterion: "an agent proposal appears as
a diff, and approval creates a versioned entry with provenance." On
2026-11-29 the user decided who may propose (decision D14).

## Decision
- **Who:** only an agent with an approved key and an active grant.
  - Pending or denied callers get a tool error, and nothing is stored.
- **What:**
  - **create:** a new entry in user scope, the agent's own agent scope,
    or the caller's current workspace.
  - **update** or **delete:** only an entry the agent can see under its
    grant, named with the version the agent saw (`target_version`).
  - Restricted targets need `include_restricted` in the grant.
- **Validation:** the draft is validated like any user write, including
  typed data (ADR-0009). Invalid drafts are refused with an error.
- **Limits:**
  - At most 20 pending proposals per agent.
  - A new proposal for the same target from the same agent supersedes
    the older one.
  - `reason`: 1..512 characters.
- **Proposals grant nothing and are not reads.** Proposing does not
  write an access event. The tool result reveals no entry content.
- **Approval:**
  - The user may edit the draft before approving.
  - Approving writes the entry in the same transaction:
    - **create:** a new entry;
    - **update:** a new version;
    - **delete:** a soft delete.
  - The written entry gets `source = agent_proposal:<agent_id>`, which
    stays on every later version until the user edits the entry
    themselves.
  - The proposal records `result_entry_id` and `result_version`.
- **Stale targets:**
  - If the target's current version differs from `target_version`, a
    plain approve fails with `stale` and marks the proposal `stale`.
  - The UI then shows three texts: the version the agent saw, the
    current one, and the draft.
  - The user can approve with `rebase`, which applies the draft (as they
    may have edited it) to the current version.
- **Statuses:** `pending`, then `approved`, `rejected`, `superseded` or
  `stale`. A `stale` proposal can still be approved with rebase, or
  rejected.
- **Provenance in the UI:** entries from proposals show the agent and a
  link to the proposal. The ledger keeps recording reads only.

## Options considered
- *Any approved key, grant not required:* an agent whose grant was
  revoked could keep proposing. Rejected.
- *Own agent scope only:* safest, but agents could not suggest
  user-wide preferences, which is the main use. Rejected.
- *Auto-approve rules:* out of scope for M3; added by
  [ADR-0019](ADR-0019-approval-rules.md).

## Consequences
- A proposal is a stored draft entry. It goes through the same
  validation and merge rules once approved.
- `source` now has two values in practice, and the UI must show both.
