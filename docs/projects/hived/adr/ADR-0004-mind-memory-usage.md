# ADR-0004: mindD memory usage

## Status
Draft. Decision (a) below applies from M1 regardless of whether the proposal in
Decision (b) is accepted. M1 implements it as described in "M1 implementation".
The context section records what was true when this ADR was written.
The proposal in (b) shipped in mindD v0.4.0, and the Keeper uses it since
hiveD v0.5.0: see
"Update: key prefixes" (hiveD#66), which closes the gap that (a) records for
every mindD that enforces the claim.

## Context

`docs/PROJECT.md` §9 assumes hiveD can scope a Run's mindD capability
token to a hierarchical path like `colony/<c>/agent/<a>/run/<r>` and
`colony/<c>/session/<s>`. Checking that assumption against mindD
(formerly MemorySidecar) as it actually exists today surfaced a real gap:

- mindD's PASETO v4 capability scope (`internal/auth`, `IssuePASETO`) is
  `{tenant string (required), agent string (optional), namespaces
  []string (glob patterns), ops []string}`. There is **no client-driven,
  hierarchical path concept**. A token scopes to a flat `tenant` string
  plus glob-matched namespace patterns (e.g. `kv/scratchpad`,
  `kv/tool-*`), not to an arbitrary nested path a caller supplies.
- Namespaces themselves are **admin-predeclared** in mindD's server
  config (`NamespaceConfig{Block, Name, Backend, ...}`), not created
  dynamically by a client. mindD has no native concept of a "run" at all.
- mindD exposes **no importable Go SDK package**. The only Go client code
  in that repo is `cmd/mindctl/dataplane.go`, which lives inside mindD's
  own module and imports its generated protobuf/connect stubs directly
  (`github.com/vibed-project/mindD/gen/mindd/{kv,episodic,semantic,artifact,lease}/v1`).
  A hiveD Go client would need to either import those generated packages
  directly (which the import-boundary check in `scripts/check-import-boundary.sh`
  currently forbids by design; see ADR-0001) or hand-write its own thin
  gRPC/connect client against mindD's public proto.
- FYI, not a discrepancy to resolve: mindD has a sixth block, `graph`,
  that `docs/PROJECT.md` §9 doesn't mention. hiveD ignores `graph` for
  now; it's available but unused, not a gap.

## Decision

### (a) Interim mapping hiveD adopts, independent of (b)

Until (if ever) mindD grows hierarchical/dynamic namespace scoping, hiveD
maps its model onto mindD's existing flat one as follows:

- **Colony → mindD's `tenant` claim.** `tenant = "<colony>"`. This is the
  isolation boundary mindD can enforce today (`QualifyNamespace`/
  `StorageTenant` prefix storage by `tenant`), so it is the right anchor
  for hiveD's coarsest isolation unit too. **That enforcement is opt-in**:
  mindD only partitions storage by tenant when its server config sets
  `tenant_isolation: true`; with the default `false`, every tenant shares
  one partition and the `tenant` claim is not an isolation boundary at
  all. Any mindD instance hiveD talks to must run with
  `tenant_isolation: true`, and hiveD's compose/Helm deployments set it.
- **Agent → mindD's optional `agent` claim**, when per-agent isolation
  within a colony is needed, rather than folding it into `tenant` as a
  compound string. This uses the field mindD already defines for this
  purpose instead of inventing a naming convention on top of `tenant`.
- **Block-level scoping → mindD's namespace glob patterns**, narrowed to
  whichever predeclared namespaces the deployment has configured for that
  colony (`kv/*`, `episodic/*`, `semantic/*`, `artifact/*`, `lease/*`).
- **Run → an application-level key/session-prefix convention, not a
  mindD auth scope.** hiveD prefixes keys and episodic session IDs with
  `run/<runID>/...` inside the namespaces a Run's token already grants
  access to. This is a **namespacing convention for organizing data, not
  an isolation boundary.**

  **Security consequence to record honestly:** under this interim
  mapping, a compromised or leaked Run identity/capability token can read
  and write sibling Runs' memory within the same colony (and agent, if
  the `agent` claim is used), because mindD has no way to scope a token
  to a single run's keys. This is a real, accepted gap until (b) lands or
  an equivalent mechanism is built. It must stay visible. Do not let a
  later implementation quietly treat the `run/<runID>/` prefix as if it
  were a security boundary.

- **Block-to-purpose mapping** (per `docs/PROJECT.md` §9, unchanged by
  this gap): `kv` → Drone working state and checkpoints; `episodic` →
  Run step/event transcript; `semantic` → retrievable agent knowledge;
  `artifact` → large Run outputs/blobs; `lease` → single-writer
  coordination between sibling Runs sharing a scope.

### (b) Cross-repository feature request

hiveD will file a feature proposal against mindD requesting
client-driven, hierarchical/dynamic namespace-pattern support: the
capability that would let a token be scoped to something like a specific
run's keys rather than only to predeclared, admin-configured namespace
globs.

**The proposal must be worded generically** (e.g. "support for
hierarchical capability scoping for multi-tenant, multi-agent-orchestration
use cases") **and must not name hiveD** if mindD's issue tracker is
public. This mirrors the discipline already established elsewhere in this
workspace, where the public vibeD repository never references its private
sibling projects by name; the same boundary applies here in reverse (a
private/internal-facing project referencing mindD in a public-facing
mindD artifact).

**Filed 2026-08-22 as
[mindD#64](https://github.com/vibed-project/mindD/issues/64):**
"Key-prefix scoping for capability tokens". It proposes an optional
`KeyPrefix []string` on the capability scope (claim `key_prefixes`),
enforced next to `PermitsNamespace`: empty keeps today's behaviour
byte-for-byte; non-empty confines every op's key (kv key, episodic
session id, artifact id, lease name, semantic document id) to a listed
prefix, with Range/List/Search clipped rather than rejected. Hierarchy
falls out of plain prefixes, which is exactly what the `run/<runID>/`
convention in (a) needs to become a real boundary. Update this ADR's
Status when mindD's maintainers respond.

## M1 implementation

- **Client.** The `kv` and `episodic` protobuf files of mindD `v0.3.0` (and
  `common`, which `episodic` imports) are vendored unmodified in
  `third_party/mindd`. Go code is generated from them under hiveD's module, and `internal/memory` calls it with connect-go in gRPC
  mode, so hiveD needs neither mindD's module nor grpc-go. Later mindD code
  has a public Go client, `pkg/client`. It is part of mindD's module, which
  the import boundary excludes, and it brings grpc-go, so hiveD does not use
  it.
- **Version.** The compose file pins the mindD `v0.3.0` image by digest, and
  `make test-mind` and CI run that image.
- **Namespaces.** One `kv` and one `episodic` namespace for all Runs, by
  default `hived-state` and `hived-transcripts`, declared in mindD's
  configuration. `semantic`, `artifact` and `lease` are not used in M1.
- **Token.** Tenant is the Colony and agent is the Agent. Namespaces are the
  two exact names. Operations are exactly `kv.get`, `kv.put`,
  `episodic.append` and `episodic.range`: no delete, scan, tail or expire, and
  no wildcard or bare verb, which mindD would read more broadly.
  `DroneService.Bootstrap` returns it and `Heartbeat` refreshes it together
  with the Run token, with the same one hour lifetime.
- **Keys.** The manifest gives the prefix `run/<uid>/` and the session ID
  `run/<uid>`. Every `kv` key **and every episodic `dedup_key`** must start
  with the prefix: mindD scopes both to the namespace, so two Runs of a Colony
  using the same dedup key would get each other's event back.
- **Configuration.** `HIVED_MIND_ENDPOINT`, `HIVED_MIND_SIGNING_KEY_FILE` and
  `HIVED_MIND_CONTAINER`, all or none, only with an executor. The Keeper
  refuses a mind key that is also one it trusts. It does not call mindD
  itself.
- **Replaced attempts.** mindD cannot tell that an attempt was replaced. A
  Cell that survived replacement could write until its token expired, so the
  Scheduler never creates the next Cell before the old one is gone.

## Update: key prefixes (hiveD#66)

mindD#64, released in mindD v0.4.0, added an optional `key_prefixes`
claim, enforced on kv, lease, artifact, episodic, semantic and graph. The
Keeper now confines every Run's mindD token with it, in the object form:

- `kv/<kv namespace>` to `run/<uid>/`, the Run's key prefix;
- `episodic/<episodic namespace>` to `run/<uid>`, its session id. mindD
  confines episodic events by `session_id`; the id has no trailing slash,
  and since Run UIDs have a fixed length no other Run's session starts with
  it. mindD also refuses a `dedup_key` another session's event holds.

With a mindD that enforces the claim, the `run/<uid>/` convention of (a) is
an access boundary: a Run's token cannot read, overwrite or list another
Run's checkpoint, or read or append to its transcript, in the same Colony.
The key layout is unchanged, as (a) intended, so no data moves.

mindD v0.3.0 and older ignore claims they do not know, so against them a
token keeps reaching the whole Colony, as before; the Keeper cannot tell the
difference. The boundary therefore needs mindD v0.4.0 or later, the first
release with the claim (mindD `main` from commit `ea51967`). Until hiveD pins that release,
`deploy/compose` keeps v0.3.0 and the acceptance test of the boundary,
`TestMindSeparatesRunsOfAColony`, runs only when `scripts/test-mind.sh` is
given a newer image (`HIVED_MIND_IMAGE`).

## Consequences

- No mindD Go client code and no real mindD integration ships in M0. The
  M0 `deploy/compose` includes a mindD service definition gated behind
  the `mind` compose profile, documented but not started by default (see
  the docker-compose plan). It exists as a placeholder for M1, not a
  working integration.
- M1's mindD client will be hand-written against mindD's public
  connect-go stubs (imported as a separate dependency, not via
  `github.com/vibed-project/mindD/gen/...` inside mindD's own module tree) or generated from
  mindD's published proto, whichever is cleaner once M1 scopes that work.
  This ADR does not decide that mechanism, only the claim/path mapping.
- The `run/<runID>/` key-prefix convention is designed so the **key
  layout survives unchanged** if/when mindD adds real hierarchical
  scoping. Only the auth boundary tightens, from "colony+agent" to
  "colony+agent+run". No data migration should be needed at that point.
- If mindD's maintainers accept the proposal and hierarchical scoping
  ships, this ADR is superseded by a new ADR documenting the tightened
  mapping; this document's Status line is updated to point at it.

## Alternatives considered

- **Block on mindD shipping hierarchical scoping before starting M1's
  memory integration.** Rejected: this would make hiveD's M1 milestone
  dependent on a cross-repo feature with no committed timeline. The
  interim mapping in (a) lets M1 proceed now and tightens later without a
  data-layout change.
- **Encode `run` into the `tenant` claim instead of a key prefix** (e.g.
  `tenant = "<colony>.<agent>.<run>"`). Rejected: this would create a new
  predeclared-namespace-and-tenant combination per Run, which doesn't fit
  mindD's admin-predeclared namespace model at all. Namespaces aren't
  meant to be created dynamically per Run, and tenant churn at Run
  granularity would be operationally worse than the accepted interim
  isolation gap.
- **Give up on hierarchical scoping and treat colony-level isolation as
  sufficient long-term.** Rejected: run-level isolation is directly
  relevant to hiveD's threat model (a compromised agent's tool-calling
  code should not be able to read another Run's memory by default), so
  this is worth pursuing via (b) rather than accepting permanently.

## Update: mindD with SPIFFE (vibeD ADR-0003)

A Cell never holds an SVID, so with SPIFFE on mindD it calls mindD's
token-only port, where the capability token alone decides, as it always
has. The Keeper tells the Drone, in the Bootstrap manifest's memory config,
how to check mindD's certificate: the trust anchors (`ca_pem`, from
`HIVED_MIND_CA_FILE` or the Keeper's own SPIFFE bundle) and, for an
X.509-SVID, the SPIFFE ID it must carry (`server_id`), checked instead of
the host name. Both are public. The Drone still makes no decision: it
verifies the server it was told to trust.

