# ADR-0023: Registry credentials for oci:// artifacts

## Status

Accepted (2026-12-13)

## Context

`oci://` artifact pulls (ADR-0019) authenticate anonymously: on a 401 the
resolver requests an anonymous Bearer token, which covers public GHCR and
Docker Hub repositories. ADR-0019 left private registries for later, and
the threat model lists them as a known gap. Model artifacts are often
proprietary (a learned router trained on a customer's traffic, a tuned
classifier), so they live in private repositories on GHCR, ECR, GAR, ACR,
Harbor or a self-hosted registry. Today such an installation has to fall
back to `https://` with a pre-signed URL, which loses the manifest trust
chain and cosign verification (ADR-0022).

Kubernetes already has a standard shape for registry credentials: the
`kubernetes.io/dockerconfigjson` Secret, whose `.dockerconfigjson` key holds
the same JSON `docker login` and `podman login` write
(`{"auths": {"<registry>": {...}}}`). Platform teams know how to create,
rotate and scope these.

## Decision

- `ROUTED_REGISTRY_AUTH_FILE=<path>` points the artifact resolver at a
  Docker config JSON file. The router, `routedctl models pull` and anything
  else using `Resolver::from_env` honour it; in Kubernetes it is a mounted
  `kubernetes.io/dockerconfigjson` Secret (the chart's existing
  `extraEnv` / `extraVolumes` values wire it, like the cosign key).
- Credentials are looked up by the `oci://` URI's registry host
  (`host[:port]`). Keys in the file are normalised by dropping a scheme and
  any path, so `https://ghcr.io/v1/` and `ghcr.io` both match `ghcr.io`.
  Docker Hub's legacy key (`index.docker.io`) also matches `docker.io` and
  `registry-1.docker.io`.
- Supported entry fields: `auth` (base64 `user:password`) or `username` +
  `password`. Entries that only carry `identitytoken` or `registrytoken`,
  and files that delegate to `credsStore` / `credHelpers`, are rejected for
  that host with a diagnostic that names the field: the router never
  executes credential helper binaries.
- Use of the credentials follows the registry's challenge, as container
  runtimes do. On a `Bearer` challenge the token request to the realm
  carries HTTP Basic credentials; on a `Basic` challenge the registry
  request itself carries them. A host without an entry keeps the anonymous
  flow, so public artifacts keep working with the file set.
- Credentials are only ever sent over HTTPS. The one exception is
  loopback registries (`localhost`, `127.0.0.1`, `[::1]`), which ADR-0019
  already allows over plain HTTP for tests and kind. A Bearer realm on
  plain HTTP for any other host gets no credentials, and the pull fails.
  Authorization headers are not forwarded on redirects (the HTTP client's
  default, now pinned explicitly), so blob redirects to object storage
  never see a token.
- The file is read on every `oci://` pull, not at startup. Kubernetes
  updates mounted Secret files in place, so rotated credentials (ECR's
  12-hour tokens, for example) apply to the next pull without a restart.
- Fail closed: when the variable is set but the file is missing, unreadable
  or not valid JSON, every `oci://` pull fails with a diagnostic instead of
  falling back to anonymous access. This mirrors
  `ROUTED_ARTIFACT_COSIGN_PUB` (ADR-0022).
- Credentials, tokens and the file's content never appear in logs, spans,
  errors or `Debug` output. Diagnostics name the registry host and the
  file path only.
- Trust is unchanged. Credentials decide whether a pull is allowed, never
  whether an artifact is trusted: the digest pin, the manifest-layer chain
  and optional cosign verification apply exactly as before, and the cache
  key stays the manifest digest.

## Consequences

- Private-registry model artifacts keep the full `oci://` trust chain and
  can be cosign-verified, which closes the last artifact gap in the threat
  model.
- One more Secret to manage. Read access to the router's pod spec and
  mounted volumes now also exposes pull credentials for the model
  registry; scope those credentials to pull-only on the model repositories.
- No new dependencies: parsing uses `serde_json`, and Basic auth encoding
  uses `base64ct`, both already in the crate.

## Alternatives considered

- Running credential helpers (`docker-credential-ecr-login`, ...): rejected
  for the router. It would mean executing arbitrary binaries named by a
  config file on the request-serving path and shipping them in the image.
  Installations that need short-lived tokens refresh the Secret instead
  (the standard pattern for image pull secrets, for example via an
  external-secrets or token-refresher controller).
- `identitytoken` (OAuth2 refresh token) support: deferred. It is what some
  `docker login` flows write for ACR. A service principal's username and
  password work through Basic today; the refresh-token grant can follow
  when someone needs it, without changing the file format.
- Separate `ROUTED_REGISTRY_USERNAME` / `_PASSWORD` variables: rejected.
  They cover one registry, do not match the Kubernetes Secret type
  platform teams already manage, and put credentials in the environment,
  where they leak into process listings and crash reports more easily
  than a file.
- Reading the file once at startup: rejected, since it would make every
  credential rotation a router restart.
