# ADR-0026: Certificate reload without restart

## Status

Accepted (2026-12-13). Supersedes the rotation note in ADR-0021 and the
rotation consequence in ADR-0015.

## Context

The operator's snapshot gRPC server (ADR-0021), the router's snapshot client
and the admission webhook (ADR-0015) read their PEM files once at startup.
cert-manager renews certificates well before they expire and updates the
mounted Secret in place, but the processes kept the old material until a pod
restart. Short-lived certificates therefore needed a restart schedule, and
the webhook's documented rotation (delete the Secret, `helm upgrade`) left the
operator serving the old certificate against the new `caBundle` until someone
restarted it.

## Decision

- Servers (snapshot gRPC with `--snapshot-tls-dir`, admission webhook) do the
  TLS handshake themselves with a configuration that follows the directory:
  `routed_proto::tls::ReloadingServerTls`. On a new connection it re-reads the
  files, at most every 5 seconds, and rebuilds the configuration when their
  bytes changed. The snapshot gRPC server hands established TLS streams to
  tonic (`serve_with_incoming`) instead of using tonic's static TLS
  configuration.
- The router re-reads its client directory on every (re)connect of the
  snapshot stream.
- A rotation that cannot be loaded (missing file, malformed PEM, a key that
  does not match the certificate) is logged as a warning and the last good
  configuration stays in use; the next check retries. At startup the same
  problems are still fatal, so a misconfiguration is caught early.
- Established connections keep the session they negotiated. Certificates are
  only checked during the handshake, so a long-lived snapshot stream does not
  need to reconnect when a certificate is renewed.
- Flags, file layout and defaults do not change.

## Consequences

- cert-manager renewals and CA rotations apply without restarts, within the
  kubelet's Secret sync delay (typically up to a minute) plus 5 seconds.
- Revoking trust (removing a CA from `ca.crt`) only affects new connections.
  To cut off an existing router immediately, restart the operator.
- During a webhook rotation the API server may trust the new CA before the
  operator serves the new certificate. With `failurePolicy: Fail` that window
  rejects writes, so rotate when no routing change is due.
- routeD owns the TLS accept loop for the snapshot server (handshake timeout,
  ALPN `h2`). `routed_proto::tls::server_mtls` stays for embedders that want
  tonic's static configuration.

## Alternatives considered

- Restart on change (a checksum annotation or a reloader controller):
  rejected. Restarts drop every router's snapshot stream at once, and an
  annotation only sees changes made through Helm, not cert-manager renewals.
- File watching (inotify): rejected. Kubernetes updates Secret volumes by
  swapping a symlink, which needs careful watch handling. A rate-limited
  read on new connections is simpler, and connections are rare.
- Closing established connections after a rotation: rejected for now. It
  forces every router to reconnect for no security gain when a certificate is
  renewed, which is by far the most common rotation.
