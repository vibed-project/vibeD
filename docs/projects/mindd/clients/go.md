---
title: Go client
sidebar_position: 6
---

# Go client

`github.com/vibed-project/mindD/pkg/client` is the Go client for the gRPC API.
It handles transport and credentials, and hands you the generated clients, so
every RPC and field is available.

It is part of the mindD module, so pin the release of the server you run:

```bash
go get github.com/vibed-project/mindD/pkg/client@v0.4.0
```

## Connect

```go
c, err := client.Dial(ctx, "dns:///mindd:7777",
	client.WithTLS(nil),
	client.WithTokenSource(client.FileToken("/var/run/secrets/mindd/token")))
if err != nil {
	return err
}
defer func() { _ = c.Close() }()

resp, err := c.KV().Get(ctx, &kvv1.GetRequest{Namespace: "scratchpad", Key: "k"})
```

`Dial` needs exactly one transport:

| Option | Use |
|---|---|
| `WithTLS(cfg)` | TLS. `nil` verifies against the system roots. Set `Certificates` for [mTLS](../ops/tls.md) |
| `WithInsecure()` | Plaintext. The token is readable on the network path, so keep this to loopback or an already protected network |
| `WithUDS(path)` | The server's Unix domain socket. Pass an empty target |

`Dial` does not connect. The first call does, and reports an unreachable server
or a bad certificate.

`KV()`, `Episodic()`, `Semantic()`, `Artifact()`, `Lease()`, `Graph()` and
`Admin()` return the generated clients. Request and response types are in
`github.com/vibed-project/mindD/gen/mindd/<block>/v1`.

## Tokens

A `TokenSource` is asked for the
[capability token](../concepts/capabilities.md) before every call.

| Source | Reads |
|---|---|
| `StaticToken(s)`, or `WithToken(s)` | a fixed string |
| `EnvToken(name)` | an environment variable, on every call |
| `FileToken(path)` | a file, again whenever it changes, such as a projected Kubernetes secret. If the file cannot be read, calls fail |

### Acting for a caller

`WithCallToken` replaces the source for the calls made with one context:

```go
resp, err := c.KV().Get(client.WithCallToken(ctx, callerToken), req)
```

An empty per-call token fails with `Unauthenticated`. It never falls back to the
source, so a request that arrived without a token cannot run with the service's
own rights.

A service that only ever acts for its callers should have no source at all.
Then a call that was not given a token carries none, and the server refuses it.

## Streams

The generated streaming methods work as usual. These helpers are shorter:

```go
for item, err := range c.ScanKV(ctx, &kvv1.ScanRequest{Namespace: "scratchpad", IncludeValues: true}) {
	if err != nil {
		return err
	}
	fmt.Println(item.GetKey())
}
```

| Helper | RPC |
|---|---|
| `ScanKV` | `KV/Scan` |
| `RangeEvents` | `Episodic/Range` |
| `TailEvents` | `Episodic/Tail`. Runs until you leave the loop or cancel the context |
| `ScanRecords` | `Semantic/Scan` |
| `ListArtifacts` | `Artifact/List` |
| `PutArtifact(ctx, init, reader)` | `Artifact/Put`. If the reader fails, the upload is cancelled and nothing is stored |
| `OpenArtifact(ctx, namespace, id)` | `Artifact/Get`, as metadata and an `io.ReadCloser`. Close it |

An iterator yields an error once and then ends. Leaving the loop cancels the
stream.

## Retries, timeouts and keepalive

- **Retries.** A read-only RPC that fails with `Unavailable` is attempted up to
  four times with backoff. A stream is retried only if it has delivered nothing.
  The client never retries a write: an `Append` without a `dedup_key` would be
  applied twice. gRPC may still resend a call that never left the client.
- **Timeouts.** There is none by default. `WithDefaultTimeout(d)` bounds unary
  calls that have no deadline, and leaves streams alone.
- **Keepalive.** The client pings every five minutes while a call is open. This
  is the shortest interval the server accepts: a client that pings more often is
  disconnected, which would end a quiet `Tail`. `WithKeepalive` changes it.

`WithDialOptions` passes any other gRPC dial option through, for example for
instrumentation.

## Example

[`examples/go`](https://github.com/vibed-project/mindD/blob/main/examples/go/main.go)
writes to and reads from all six blocks.
