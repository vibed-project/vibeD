# ADR-0008: Drone loop, checkpoint and resume

## Status
Draft. Implemented in `internal/drone` and `cmd/drone` (M1).

## Context

A Cell can die at any moment: the host restarts, the Keeper declares it lost,
someone kills the container. The Keeper then starts a new Cell for the same
Run, and the Run must go on from where it was, without asking the model the
same question again and without running a tool twice. Everything the new Cell
knows has to come from the Run's memory, and what the Drone does before and
after each effect decides whether that is possible.

## Decision

- **The loop.** The Drone builds a transcript (the AgentVersion's instructions
  as a system message, then the Run's input as the first user message), asks
  the model for a reply through the Model Gateway, runs the tool calls in the
  reply through the Tool Broker, adds their results to the transcript, and
  asks again. A reply with no tool calls is the Run's output: the Drone calls
  `Finish` with phase `SUCCEEDED` and `result.output` set to its text.
- **The input.** An input that is an object with only a `prompt` string is sent
  as that text. Any other input is sent as JSON. With no input the message is
  "Begin.".
- **The checkpoint.** The whole transcript is one kv entry, `<key prefix>checkpoint`,
  in the Run's mindD namespace. It is saved after every model reply and after
  every round of tool results. A replacement Cell loads it and continues from
  its last message.
- **A reply is saved before any of its tools run.** If it were not, a Cell that
  died during a tool would ask the model again after the restart, get a
  different reply with different call ids, and the Broker could not tell that
  the tool had already run. With the reply saved, the new Cell finds tool calls
  with no answer in the transcript and runs those calls with the same ids. The
  Broker answers a call it has already run from its record (ADR-0007), so each
  tool runs at most once.
- **Call ids.** They are the model's own. An empty, repeated or over-long id is
  replaced by `call_<step>_<index>` before the reply is saved, so the ids a
  resumed Cell uses are the ones the Broker saw. The step is the number of
  replies before this one.
- **Log of what was said.** Each message is also appended to the Run's episodic
  memory, under a `dedup_key` made of the key prefix, the step and the place in
  the step (`step/2/tool/1`). The attempt is not in the key, so a replacement
  Cell that repeats an append writes nothing new. Every key starts with
  `MemoryConfig.key_prefix`, which the Drone checks. When mindD answers an
  append it returns the first event written under the key, and the Drone checks
  that it is the one it sent: two writers that disagree stop the Drone.
- **Only one Cell writes.** The checkpoint is written with mindD's `if_version`
  set to the version the Cell last read or wrote. A Cell that was replaced but
  still runs finds that the version moved, and stops without calling `Finish`.
  The first write of a new Run has no version to check.
- **Repeatable tools.** A tool descriptor says `repeatable` when asking again
  under a new call id is safe and may give a newer answer. The Broker sets it
  for `wait_run` only. The Drone repeats such a call while the answer says
  `done: false`, under ids `<id>~2`, `<id>~3`, and so on. A Cell that dies and
  resumes asks the same ids, which the Broker replays, and goes on from the
  first it has not seen. The model never spends a step on polling.
- **Tool results are for the model.** A tool that fails, is refused, or has an
  unknown outcome is a result in the transcript, as the Broker returns it. A
  call whose arguments are not a JSON object is not sent. Only a Run that is
  over, or a Keeper that cannot be reached, stops the loop.
- **Model Gateway answers** (ADR-0006): `call_in_progress` is asked again until
  it clears; `run_token_budget_exhausted` and any other refusal of the request
  fail the Run with a message; `attempt_not_current` and `run_cancelled` stop
  the Drone without `Finish`; 429, 5xx and 401 are asked again a few times and
  then fail the Run; a gateway that cannot be reached is asked again until the
  Run ends.
- **Keeper calls** are repeated while the Keeper is away (`Unavailable` and
  similar), with a growing wait. `Bootstrap` is asked again only when the
  Keeper could not be reached, because it succeeds once per attempt. A
  `FailedPrecondition` or `PermissionDenied` from a Heartbeat, a Finish, or a
  Broker call means the attempt is not the Run's current one, and the Drone
  exits without `Finish`.
- **Heartbeat** is sent at start, every 10 seconds, and after every step. It
  carries the step and the checkpoint reference. `CANCEL` stops the loop and
  the Drone exits without `Finish`; `PAUSE` holds the loop before the next
  model or tool call until `RESUME`. Refreshed tokens replace the old ones.
- **Limits.** `limits.max_steps` (100 if unset) counts model replies; past it
  the Run fails. `limits.timeout` is counted from the Run's first start, and
  past it the Run fails. The Keeper enforces the same time limit and may get
  there first. Token budgets are the Gateway's.
- **No policy.** The Drone refuses nothing and allows nothing. It runs what the
  model asks and shows the model what the Broker answers.

## Consequences

- A crash between a model's answer and the save of the reply asks the model
  again, and pays for it again. Nothing else is repeated.
- A crash after a tool ran and before its result is saved is safe: the new Cell
  asks again with the same call id and gets the recorded answer, or an
  unknown outcome (ADR-0007).
- The transcript grows without bound inside one kv value. A long Run will meet
  mindD's value limit before it meets `max_steps`. Summarising old steps is
  not built.
- There is one reply per model call: no streaming.
- The output is the model's last text. `io.output_schema` is not enforced.
- The Drone keeps nothing on disk, so a Cell can be replaced anywhere.

## Alternatives considered

- **Save only after the tools.** Rejected: see "A reply is saved before any of
  its tools run".
- **Record every message as its own event and rebuild from the log.** Rejected
  for the checkpoint: a read of the whole log per resume and an ordering
  problem when two Cells overlap. The log is kept for readers, not for resume.
- **Let the model poll `wait_run`.** Rejected: each poll is a model call and a
  step.
- **Make the Drone ask the Keeper whether a call is allowed.** Rejected:
  policy belongs to the Keeper, and the Broker already denies what the
  AgentVersion does not declare.
