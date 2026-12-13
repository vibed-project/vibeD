---
title: Ingest (preview)
sidebar_position: 4
---

# Ingest (preview)

`mindd-ingest` is the intake half of the [context plane](../concepts/architecture.md):
it reads documents from sources and stores them, and what it makes of them, in
mindD. It is a **client** of mindD. It never touches a database or a driver; it
calls the same gRPC API as any agent, with a token of its own.

:::info Not released yet
`mindd-ingest` is on `main` and ships in the next release; v0.3.0 and earlier
do not include it. Until then, build it from a checkout (`make build` produces
`bin/mindd-ingest`) or build the container image yourself (see
[Docker image](../deploy/docker.md#build-it-yourself)).
:::

:::note Preview
Four connectors ship, [`fs`](#fs-a-directory-tree), [`s3`](#s3-a-bucket),
[`git`](#git-a-repository) and [`push`](#push-documents-sent-over-http), and
one pipeline, [`text`](#the-text-pipeline), for plain text, Markdown, HTML, PDF,
DOCX and PPTX. The binary ships in the release archives and in the container
image, and the Helm chart can run it (see below).
:::

## What it does to a document

For every item a source reports as new or changed:

1. stores the raw bytes as an artifact, which is the lineage anchor;
2. extracts and shapes them into chunks, and optionally graph nodes and edges;
3. upserts the chunks as semantic records, at most 64 per call;
4. retires the previous revision's records;
5. appends one audit event, then records the new state.

Every record, node and the audit event carry a
[`derived_from`](../concepts/lineage.md) reference to the raw artifact, with its
SHA-256 and the chunk's location (`page=3`, `row=118`).

Each step is safe to repeat, so a crash at any point is repaired by running
again. Between steps 3 and 4 both revisions are live; recall is meant to keep
only the newest per document. A change to a source's access list, or to the
pipeline's name, options or version, processes its items again even if their
revision did not change.

A source that goes A, B, A does not reuse A's ids: each attempt carries a
generation counter, so A's first validity period is kept.

## Commands

```bash
mindd-ingest --config ingest.yaml validate [--sample N]
mindd-ingest --config ingest.yaml sync <source> [--retry-failed]
mindd-ingest --config ingest.yaml run
```

- **`validate`** checks the config, builds each source's connector and pipeline,
  and reaches every namespace with a read-only call, so a wrong token or a
  missing namespace shows before the first sync. It cannot test the audit
  namespace, which the token may only append to. `--sample N` also runs the
  first N items of each source through the pipeline and prints the chunks it
  would make, writing nothing.
- **`sync <source>`** makes one pass and prints what it did. It exits non-zero
  if the pass itself failed, not if single items did; those are counted and
  kept for the next run. `--retry-failed` also retries items that were parked.
- **`run`** syncs every source at start and then every `interval`, with a little
  jitter, until stopped by SIGINT or SIGTERM. A source held by another replica
  is skipped; one that fails does not stop the others. It also serves the
  `push` sources on `listen.http`; those are never synced, and `sync` refuses
  them.

## Configuration

```yaml
mindd:
  addr: "dns:///mindd:7777"
  token_env: MINDD_INGEST_TOKEN        # or token_file, which is re-read on every call
  tls: { ca_file: /etc/mindd/ca.crt }  # or insecure: true for local development
  timeout: 30s                         # optional default deadline
state:
  kv: ingest-state                     # cursors and per-item state
  lease: ingest-locks                  # one lock per source
  audit: ingest-audit                  # one event per changed item
observability:
  logging: { level: info, format: json }
  metrics: { addr: ":9092" }           # Prometheus; leave out to turn off
listen:                                # only for push sources
  http: ":8082"
  tls: { cert_file: /etc/tls/tls.crt, key_file: /etc/tls/tls.key }   # without it, plaintext
sources:
  - name: docs                         # lower case, digits, - and _, up to 32
    connector: <name>
    options: {}                        # the connector's settings
    interval: 5m
    pipeline: { name: <name>, options: {} }
    targets: { artifact: raw, semantic: knowledge, graph: entities }  # graph is optional
    on_delete: invalidate              # or purge
    limits:
      max_item_bytes: 67108864         # held in memory while an item is processed
      max_chunks_per_item: 10000
      max_items_per_run: 0             # 0 = no limit
      max_attempts: 5
      workers: 4
      lease_ttl: 30s
```

The file is strict: an unknown key is an error, and `validate` reports every
problem at once. It holds no secrets; the token comes from an environment
variable or a file.

`on_delete: invalidate` closes the records of an item that disappeared from the
source and keeps them for `as_of` reads. `purge` removes the records of every
revision and the raw artifacts for good, for erasure requests.

## Connectors

The `fs`, `s3` and `git` connectors read a source that has no change feed:
each pass lists every file or object, and an unchanged one costs one state read
and nothing else. An item that is no longer listed is processed as deleted (see
`on_delete`). They list in path or key order and resume a pass cut short by
`max_items_per_run` where it stopped. The `push` connector is the other way
round: the source sends each change itself.

A pass that lists **nothing** while items are indexed fails instead of deleting
them all: an empty listing is more often a missing mount or a wrong prefix than
a source emptied on purpose. To really empty a source, remove it from the config.

The three take the same filters, matched on the path below the root, prefix or
`path`:

| Option | Default | Meaning |
|---|---|---|
| `include` | `["*.md", "*.markdown", "*.txt", "*.html", "*.htm", "*.pdf", "*.docx", "*.pptx"]` | files to take |
| `exclude` | `[]` | files or directories to skip, whatever `include` says |
| `hidden` | `false` | also take names starting with `.` |

A pattern without a `/` matches the last element of a path (`*.md` matches
`a/b/c.md`, `drafts` matches every directory named `drafts`); a pattern with a
`/` matches the whole path. The syntax is Go's
[`path.Match`](https://pkg.go.dev/path#Match). The content type comes from the
file extension, from a fixed table, so it is the same on every machine.

If a file or object changes between listing and reading, the read fails and the
next pass picks up the new revision; stored bytes never disagree with the
revision recorded for them.

### `fs`: a directory tree

```yaml
connector: fs
options:
  root: /data/docs        # required; must exist when the source starts
  revision: stat          # stat (size and modification time) or digest (SHA-256 of the content)
  uri_base: ""            # e.g. https://wiki.example.com/docs; default file:// URIs
  include: ["*.md"]
  exclude: ["drafts"]
```

Every path is resolved inside `root`: nothing outside it can be read, and
symbolic links are skipped, not followed. `revision: digest` reads every file on
every pass; use it where modification times are unreliable (some network file
systems, files restored from backup). An item's id is its path below the root.

### `s3`: a bucket

```yaml
connector: s3
options:
  endpoint: seaweedfs.storage:8333     # required, host[:port], no scheme
  bucket: docs                         # required; must exist when the source starts
  prefix: handbook/                    # only keys under it
  region: ""                           # default: as the store reports it, else us-east-1
  secure: true                         # https; false for plain http
  path_style: false                    # force path-style requests
  access_key_env: DOCS_S3_ACCESS_KEY   # names of environment variables;
  secret_key_env: DOCS_S3_SECRET_KEY   # neither set means anonymous access
  session_token_env: ""
  uri_base: ""                         # default s3://<bucket>/<key>
```

Credentials come from environment variables only, never from the file, and
the AWS default credential chain is not consulted. The revision is the
object's ETag, and an item's id is its full key. Works with AWS S3, Cloudflare
R2, SeaweedFS, Garage and other S3-compatible stores. Without `path_style`,
buckets are addressed virtual-hosted style on AWS S3, Google Cloud Storage and
Aliyun OSS endpoints and path style on every other host.

### `git`: a repository

```yaml
connector: git
options:
  url: https://github.com/acme/handbook.git   # required: https://, http://, ssh://, git@host:path or file://
  ref: main                                   # a branch or tag; default: the remote's HEAD
  path: docs/                                 # only files under it
  include: ["*.md"]                           # as for fs, matched below path
  exclude: ["drafts"]
  hidden: false
  token_env: HANDBOOK_GIT_TOKEN               # HTTPS: an access token, from the environment
  username: ""                                # with token_env; default "git"
  ssh_key_file: /etc/git/id_ed25519           # SSH: an unencrypted private key
  ssh_known_hosts_file: /etc/git/known_hosts  # required with an SSH URL
  cache_dir: ""                               # where fetched objects are kept; default: a temporary directory
  uri_base: https://github.com/acme/handbook/blob/main/   # default: <url>#<path>
```

Each pass fetches the newest commit of `ref` (a shallow fetch: no history) and
lists every file of its tree. A file's id is its path in the repository and
its revision is its **blob hash**, so a commit that leaves a file unchanged
does not reprocess it, and a file removed or renamed in a commit is retired.
The bytes are read by that hash, so what is stored always matches the
revision listed. Each item's metadata records the commit it was listed at.

No git binary is needed: the connector is pure Go, and `file://` URLs (a
bare repository or a working copy, mounted into the container) are read in
process. Symbolic links and submodules are skipped, and Git LFS files are read
as their pointer files.

Credentials come from the environment or mounted files only: an HTTPS token
from `token_env` (GitHub and GitLab accept any user name with a token), or an
SSH key and a `known_hosts` file. The server's SSH key is always checked; there
is no option to skip it. A password in the URL is refused. With `cache_dir` on
a volume, a restart does not fetch again what it already has.

### `push`: documents sent over HTTP

```yaml
listen: { http: ":8082" }                 # required for a push source
sources:
  - name: wiki
    connector: push
    options:
      token_env: WIKI_PUSH_TOKEN          # required: the sender's secret, at least 16 characters
      uri_base: https://wiki.example.com/pages/   # default: push://<source>/<id>
    pipeline: { name: text }
    targets: { artifact: raw, semantic: docs }
```

For a system that knows when its documents change, such as a wiki, a CMS or a
build pipeline, and sends them. `mindd-ingest run` serves two routes on
`listen.http`:

```bash
# create or replace an item; the id is the rest of the path, slashes included
curl -X PUT --data-binary @guide.md \
  -H "Authorization: Bearer $WIKI_PUSH_TOKEN" -H "Content-Type: text/markdown" \
  http://ingest:8082/v1/sources/wiki/items/handbook/guide.md
# remove it
curl -X DELETE -H "Authorization: Bearer $WIKI_PUSH_TOKEN" \
  http://ingest:8082/v1/sources/wiki/items/handbook/guide.md
```

A push is processed while the sender waits, and the answer says what happened:

| Status | `outcome` | Meaning |
|---|---|---|
| 200 | `indexed`, `unchanged`, `deleted` | done: the content is stored and searchable, or removed |
| 422 | `failed` | the pipeline cannot read the content; sending it again will not help |
| 503 | `retry` | something on the way failed (mindd, the embedder); send it again after `Retry-After` |
| 400, 401, 404, 413 | | a bad id, a missing or wrong secret, no such push source, content over `max_item_bytes` |

The body is JSON: `{"source", "id", "revision", "outcome", "error"}`.
`mindd-ingest` keeps no queue: a push that did not get a 200 is the sender's to
retry, as with any webhook. Pushing the same item again is always safe.

The revision is the SHA-256 of the content, so the same bytes pushed twice
change nothing; send `X-Mindd-Revision` to use the source's own version
instead. `Content-Type` names the format (without it, or with
`application/octet-stream`, the id's extension does), and `X-Mindd-Uri` sets
the item's link. Each source has its own secret, compared in constant time.
Without `listen.tls` the secret crosses the network in plaintext: use TLS
outside a trusted network. At most `limits.workers` pushes per source are
processed at once; others wait their turn.

`validate` fails a push source when `listen.http` is not set. Any replica can
take any push.

## The `text` pipeline

```yaml
pipeline:
  name: text
  options:
    max_tokens: 400       # passage size, 50 to 8000
    overlap_tokens: 40    # repeated from one passage to the next, at most half of max_tokens
    pdf_timeout: 2m       # longest time to read one PDF, 1s to 1h
```

Tokens are estimated as characters divided by four. Each format is cut into
blocks that keep their place in the document, as a locator:

| Format | Extensions | Blocks | Locator | Title |
|---|---|---|---|---|
| Plain text | `.txt`, `.text` | paragraphs, at blank lines | `lines=3-9` | file name |
| Markdown | `.md`, `.markdown` | CommonMark blocks with GitHub tables; YAML front matter skipped | `lines=3-9` | front matter `title`, first level-one heading, file name |
| HTML | `.html`, `.htm` | headings, paragraphs, lists, tables, code, quotes | `block=4-7`, counting blocks | `<title>`, first `<h1>`, file name |
| PDF | `.pdf` | paragraphs of the text layer | `page=2-3` | document info title, file name |
| Word | `.docx` | headings, paragraphs, lists, tables | `paragraph=5-8`, counting paragraphs and tables | core properties title, first heading, file name |
| PowerPoint | `.pptx` | one section per slide: title, text boxes, tables, speaker notes | `slide=4` | core properties title, first slide title, file name |

Headings name the passages below them in every format that has any. **HTML**
pages are read without their boilerplate, by structure rather than by scoring:
`<main>` (or the page's only `<article>`) when there is one, and never
navigation, headers, footers, asides, forms, scripts or hidden elements. The
charset comes from the content type, a `<meta>` tag or the bytes. **Word**
headings are recognised by their style's outline level or its "heading N" name,
so documents written in any language are read alike; deleted text and field
codes are not read, and neither are headers, footers, footnotes or comments.
**PowerPoint** decks are read in presentation order, without footers, dates and
slide numbers.

**PDF** text is read by [PDFium](https://pdfium.googlesource.com/pdfium/), the
PDF engine of Chrome, compiled to WebAssembly and run inside the process: no
cgo and no native library to install. It is started on the first PDF (about a
second) and reads one document at a time; plan for about 400 MB of memory
when a source holds PDFs. Running headers and footers, the lines at the top or
bottom of the pages that recur on at least half of them, page numbers aside,
are dropped. A PDF that takes longer than `pdf_timeout` to read is stopped and
parked as failed. A PDF with no text layer, a scan, is parked as failed: it
needs OCR or a document-parsing model, which the `text` pipeline does not run.
Neither does it read password-protected PDFs.

Passages are cut structure first: a heading starts a new passage, blocks are
packed whole while they fit, and only a block too large for one passage is
split, code and tables at line ends, prose at sentence ends. A Markdown passage
keeps its Markdown as written; other formats are written as Markdown-like text
(`#` headings, `-` lists, `|` tables). Each record carries:

| Field | Value |
|---|---|
| `doc_id`, `chunk_index`, `uri`, `content_type` | from the item |
| `modality` | `TEXT` |
| `metadata.title` | the document's title |
| `metadata.heading_path` | the headings above the passage, joined by ` > ` |
| `metadata.locator` | where it came from, e.g. `lines=12-30` or `page=4-5` |
| `derived_from` | the raw artifact, its SHA-256, and the same locator as fragment |

A file that cannot be read (a text file with a NUL byte near its start, a
broken or encrypted PDF, an Office file that is not a valid package or whose
parts decompress to more than 256 MB) or whose type has no extractor is parked
as `failed` at once instead of retried.

## The token

Give the ingest deployment its own token, limited to its namespaces:

```bash
mindctl token issue --tenant acme --agent ingest --ttl 24h \
  --ns 'artifact/raw,semantic/knowledge,graph/entities,kv/ingest-state,lease/ingest-locks,episodic/ingest-audit' \
  --ops 'artifact.*,semantic.*,graph.*,kv.*,lease.*,episodic.append'
```

It needs no `admin.inspect`. Run one deployment per trust zone: whoever holds
this token can write to every target namespace.

## What it keeps in mindD

| Where | Key or event |
|---|---|
| kv `state.kv` | `src/<source>/cursor` and `src/<source>/item/<sha256 of item id>` |
| lease `state.lease` | `src/<source>`, renewed while a sync runs |
| episodic `state.audit` | type `ingest.item`, deduplicated per revision attempt |
| artifact | `<source>.<hash16>.<rev12>`, one per revision |

The cursor moves only after everything discovered was handed to the pipeline,
so a crash discovers the same items again. An item that fails is not lost with
the cursor: its state holds it, and the next run retries it. After
`max_attempts` it is parked as `failed` until `--retry-failed`.

## Metrics

| Series | Meaning |
|---|---|
| `mindd_ingest_items_total{source,outcome}` | items by outcome: `indexed`, `unchanged`, `deleted`, `retry`, `failed` |
| `mindd_ingest_bytes_total{source}` | raw bytes fetched and stored |
| `mindd_ingest_step_duration_seconds{source,step}` | time in each step: `pending`, `artifact`, `upsert`, `graph_intent`, `graph`, `retire`, `audit`, `commit` |
| `mindd_ingest_lag_seconds{source}` | seconds since the source last synced without error; absent until the first success |

Alert on `lag` growing past a few intervals, and on a rising `failed` count.

## Running it on Kubernetes

The image holds `mindd-ingest` beside `mindd`, and the Helm chart runs it as its
own Deployment when `ingest.enabled` is true (it is off by default). The
Deployment uses the same `image.repository` and `image.tag` as `mindd`; the
v0.3.0 image has no `mindd-ingest`, so until the next release set `image.tag`
to an image you built from `main`. Create the
token Secret first; the chart never renders a token:

```bash
kubectl create secret generic mindd-ingest-token --from-literal=token="$TOKEN"
helm upgrade --install mindd deploy/helm/mindd \
  --set ingest.enabled=true \
  --set ingest.token.existingSecret=mindd-ingest-token \
  -f my-sources.yaml      # holds ingest.config.sources
```

`ingest.config` is rendered into `ingest.yaml` as above. Connector credentials
go in `ingest.extraEnv` (from a Secret you create), and an `fs` source's files
in `ingest.extraVolumes` and `ingest.extraVolumeMounts`; mount them read-only:

```yaml
ingest:
  extraEnv:
    - name: DOCS_S3_SECRET_KEY
      valueFrom: { secretKeyRef: { name: docs-s3, key: secret-key } }
  extraVolumes: [{ name: docs, persistentVolumeClaim: { claimName: docs } }]
  extraVolumeMounts: [{ name: docs, mountPath: /data/docs, readOnly: true }]
```

For `push` sources, set `ingest.config.listen.http` (for example `":8082"`):
the chart then adds a container port, a readiness probe on `/healthz` and an
ingest Service (`ingest.service.type`, `ingest.service.port`, default 8082)
for senders to reach. Leave
`ingest.config.mindd.addr` empty to point at the release's own `mindd` Service.
The three state namespaces must exist on the server. The chart refuses to render
with no sources or no token. More than one replica only buys failover: a lease
lets one replica sync a source at a time.
