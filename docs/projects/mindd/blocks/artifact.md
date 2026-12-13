---
title: Artifact
sidebar_position: 4
---

# Artifact

Blob storage with metadata. The right block for generated files:
images, audio, structured outputs, anything that's bigger than a record
and that you want to fetch back later by id.

## API

```proto
service Artifact {
  rpc Put   (stream PutRequest)  returns (PutResponse);   // client-stream
  rpc Get   (GetRequest)         returns (stream GetResponse);
  rpc Stat  (StatRequest)        returns (StatResponse);
  rpc Delete(DeleteRequest)      returns (DeleteResponse);
  rpc List  (ListRequest)        returns (stream ArtifactMeta);
}

message PutRequest {
  oneof body {
    PutInit init = 1;    // first message
    PutChunk chunk = 2;  // every subsequent message
  }
}
```

`Put` is **client-streaming**: the first message carries `PutInit`
(namespace, optional id, content type, user metadata); every subsequent
message carries `PutChunk` bytes. The service streams those bytes through
a `TeeReader → sha256` so the response carries the **server-computed
SHA-256** and **byte count** of the upload.

`PutInit` may also carry `derived_from`, up to 16 [lineage](../concepts/lineage.md)
references naming what the artifact was made from. They come back in `ArtifactMeta`
on `Stat`, `Get` and `List`, and a later `Put` of the same id replaces them. The
`s3` driver holds them in object metadata and refuses a list too large for it;
see [Lineage](../concepts/lineage.md).

`Get` is **server-streaming**: the first message carries `GetHeader`
(metadata); every subsequent message carries `GetChunk` data. Range reads
via `offset` / `length` work on every driver.

`List` **enumerates** a namespace's artifacts as a stream of `ArtifactMeta`
(metadata only, no bytes) in ascending id order. Artifact is otherwise
addressable only by known id, so `List` lets an agent discover contents without
an external index. It takes an exact-match metadata `filter`, a `start_after`
resume cursor (the last id from the previous page), and a `limit`.

## Drivers

| Driver | Notes |
|---|---|
| `memory` | In-memory map. Lossy on restart; fine for tests. |
| `fs` | Local filesystem with `<base>/<ns>/<2-char-shard>/<id>` layout and atomic temp-file-then-rename writes. Metadata in a sibling `.json`. |
| `s3` | Uses the AWS SDK for Go v2. Works against any S3-compatible store (for example AWS S3, Cloudflare R2, SeaweedFS or Garage). Per-object metadata in `x-amz-meta-*` headers. |

The service computes the SHA-256 while the bytes stream through, so a driver
learns it only after the upload. Every driver implements the optional
`metaPatcher` hook that records it. On `s3` that is a `CopyObject` of the object
onto itself with the metadata replaced, conditional on the object being the one
just written. One copy handles objects up to 5 GiB; a larger object keeps an
empty digest in `Stat` and `List`, though the `Put` response still carries it.
Objects written by 0.2.0 or earlier also have no stored digest.

## Configuration

```yaml
backends:
  - name: blob-local
    driver: fs
    options:
      base_dir: /var/lib/mindd/blobs
  - name: blob-s3
    driver: s3
    options:
      endpoint: s3.amazonaws.com
      bucket: my-bucket
      use_ssl: true
      access_key_env: AWS_ACCESS_KEY_ID
      secret_key_env: AWS_SECRET_ACCESS_KEY

namespaces:
  - { block: artifact, name: blobs, backend: blob-local }
```

How the `s3` driver talks to the store:

- **Endpoint.** `endpoint` is `host[:port]` with no scheme; `use_ssl` picks
  https or http.
- **Addressing.** Buckets are addressed virtual-hosted style on AWS S3, Google
  Cloud Storage and Aliyun OSS endpoints, and path style on every other host,
  which is what self-hosted stores expect.
- **Region.** Without `region`, the driver adopts the region the store reports
  for the bucket, and falls back to `us-east-1`.
- **Credentials.** `access_key` and `secret_key` (or their `_env` forms) go
  together. With neither set, the driver uses the AWS default credential
  chain: the `AWS_*` environment variables, shared config files, web identity
  (EKS IRSA) and ECS or EC2 instance roles. An `_env` name that resolves to an
  empty variable is a startup error, not a fallback to that chain.
- **Uploads.** `Put` streams the bytes in parts of 16 MiB or more, each sent
  as a plain signed request of known length; an object larger than one part
  is a multipart upload. Requests carry checksums only where S3 requires them,
  since many S3-compatible stores reject the AWS SDK's default checksum
  headers and trailers.

## gRPC example (HTTP/JSON gateway can't do client-stream)

```bash
# Encode the payload once for the multi-message JSON stream.
PAYLOAD_B64=$(base64 < ./generated.png | tr -d '\n')

printf '{"init":{"namespace":"blobs","id":"render-1","content_type":"image/png"}}\n{"chunk":{"data":"%s"}}\n' "$PAYLOAD_B64" | \
  grpcurl -plaintext -H "x-mindd-capability: Bearer $TOKEN" -d @ \
    127.0.0.1:7777 mindd.artifact.v1.Artifact/Put

grpcurl -plaintext -H "x-mindd-capability: Bearer $TOKEN" \
  -d '{"namespace":"blobs","id":"render-1"}' \
  127.0.0.1:7777 mindd.artifact.v1.Artifact/Stat
```

The `Put` response carries the SHA-256 the server computed while streaming.
Use it to verify integrity client-side.

## Python example

The Python SDK wraps the streaming into a bytes-in / bytes-out helper
that chunks at 64 KiB internally:

```python
ref = m.artifact.put("blobs", open("render.png","rb").read(),
                     id="render-1", content_type="image/png")
assert ref.size == ...
data = m.artifact.get("blobs", "render-1")

# Enumerate a namespace (metadata only), optionally filtered and paged.
for meta in m.artifact.list("blobs", filter={"kind": "render"}, limit=100):
    print(meta.id, meta.size, meta.content_type)
```

## Op names

| Op | Method |
|---|---|
| `artifact.put` | `Artifact/Put` |
| `artifact.get` | `Artifact/Get` |
| `artifact.stat` | `Artifact/Stat` |
| `artifact.delete` | `Artifact/Delete` |
| `artifact.list` | `Artifact/List` |

## Notes

- The HTTP/JSON gateway can't surface client-streaming RPCs. `Put` is
  gRPC-only. `Stat` / `Get` / `Delete` work over HTTP fine (server-stream
  Get emits NDJSON envelopes).
- Capability scope checks on `Put` happen after the first message
  arrives (since that's where the namespace is); a token without scope is
  rejected before any payload bytes are written to the driver.
