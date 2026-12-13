# ADR-0025: Feedback journal rotation

## Status

Accepted (2026-12-13)

## Context

With `--feedback-dir` the router appends `decisions.jsonl` and
`feedback.jsonl` (ADR-0018) and never trims them. On the chart's default
emptyDir they grow until the node's ephemeral storage runs out and the pod is
evicted. The operations guide told operators to rotate the files themselves,
but the router holds them open in append mode, so external `logrotate` needs
`copytruncate` and loses lines written during the copy.

The files have readers with different needs: log shippers (Vector, Fluent
Bit) that follow rename-based rotation by inode, simple offset-based tailers
that only notice a file shrinking, and the offline trainer, which reads whole
files.

## Decision

- The JSONL sink rotates each stream on its own, logrotate style: the active
  `<name>` is renamed to `<name>.1`, existing `<name>.k` move to `<name>.k+1`,
  files past the keep count are deleted, and a new empty `<name>` is opened.
- Two triggers, either enough:
  - size: `--feedback-rotate-bytes` (`ROUTED_FEEDBACK_ROTATE_BYTES`). The
    check runs before each write, so a record is never split across files
    and a file only exceeds the limit when a single record does.
  - age: `--feedback-rotate-secs` (`ROUTED_FEEDBACK_ROTATE_SECS`), measured
    from when the router opened the file. A restart starts the clock again.
    Empty files are never rotated.
- `--feedback-keep` (`ROUTED_FEEDBACK_KEEP`, default 5, minimum 1) rotated
  files are kept per stream.
- Rotation is off by default (both triggers 0), so existing tailers see no
  change. The chart exposes it as `feedback.rotate.{maxBytes,maxAgeSeconds,keep}`.
- A failed rotation never loses records: the writer logs a warning and keeps
  appending to the current file, retrying on the next write.
- Rotation runs on the existing writer task, off the request path. The hot
  path is unchanged: bounded channel, drop rather than block.
- The trainer accepts several files for `--decisions` and `--feedback`, so
  `decisions.jsonl*` covers a rotated journal. When one decision has several
  feedback records, the one with the latest `ts` wins regardless of file
  order.
- Record schemas and file names do not change; only `<name>.N` siblings are
  added.

## Consequences

- Disk use per stream is bounded by about `(keep + 1) * maxBytes` when the
  size trigger is set.
- Readers that track a file by byte offset alone (no inode check) lose lines
  written to the old file since their last read, and can miss a rotation if
  the new file has already grown past their offset. Such readers must follow
  renames, or rotation must stay off for them. The operations guide says so.
- Rotated files are deleted by the router, so a shipper that is far behind
  loses data once more than `keep` rotations happen. Size `keep` for the
  shipper's worst-case delay.

## Alternatives considered

- External `logrotate` with `copytruncate`: rejected as the recommended path.
  It races with the writer and needs a sidecar with its own schedule.
- Reopen on `SIGHUP` (logrotate `postrotate`): rejected. It still needs an
  external rotator in the pod and a signal path into the container.
- Timestamped file names (`decisions-20261213T120000Z.jsonl`): rejected.
  They break the fixed active file name that shippers and the trainer use,
  and numbered names are what log shippers handle by default.
- Rotation on by default: rejected for this release. It would silently break
  offset-only tailers in existing installs. It can become the default once
  known tailers follow renames.
