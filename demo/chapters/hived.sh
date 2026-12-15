#!/usr/bin/env bash
# hiveD alone: an agent run that survives a crash and obeys a Policy.
. "$(dirname "$0")/../lib.sh"
engine_up

banner "hiveD · agents that survive crashes and obey Policies"
say "The agent 'reporter' follows a script instead of a model (hiveD's provider \"fake\"). Its Cell, its"
say "tool calls and its checkpoints in mindD are real."
wait_url hiveD "$HIVED_URL/readyz"; wait_url "the feedback tools" "$FEEDBACK_URL/healthz"
curl -fsS -X DELETE "$FEEDBACK_URL/_control/calls" >/dev/null
RUN="report-$(date +%H%M%S)"

step "Apply a Colony, a Tool, a Policy and an Agent"
cmd "hived apply -f config/hived/solo.yaml"
hived apply -f /demo/solo.yaml >/dev/null
say "The Policy denies delete_feedback and holds publish_report for a person."

step "Start a Run and kill its Cell in the middle"
cmd "hived --colony solo run reporter --name $RUN"
hived --colony solo run reporter --name "$RUN" --input '{"prompt":"Write the weekly report."}' >/dev/null
kill_cell solo "$RUN" 1

step "A new Cell takes over from the checkpoint, up to the call that needs a person"
wait_phase solo "$RUN" WAITING_FOR_APPROVAL >/dev/null
expect "attempt" "$(run_json solo "$RUN" | jq -r '.status.attempt')" 2
expect "calls the tool server received" "$(curl -fsS "$FEEDBACK_URL/_control/calls" | jq -r 'join(", ")')" "list_feedback"
say "The finished step was not repeated, the denied delete was never sent, the publish is held."
hived --colony solo get approvals | sed 's/^/  /'

step "Decide"
decide
A=$(pending_approval solo "$RUN")
if [[ -n "$REASON" ]]; then
  cmd "hived --colony solo approve $A --deny --reason \"$REASON\""
  hived --colony solo approve "$A" --deny --reason "$REASON" >/dev/null
  wait_phase solo "$RUN" SUCCEEDED >/dev/null
  expect "calls the tool server received" "$(curl -fsS "$FEEDBACK_URL/_control/calls" | jq -r 'join(", ")')" "list_feedback"
else
  cmd "hived --colony solo approve $A"
  hived --colony solo approve "$A" >/dev/null
  wait_phase solo "$RUN" SUCCEEDED >/dev/null
  expect "calls the tool server received" "$(curl -fsS "$FEEDBACK_URL/_control/calls" | jq -r 'join(", ")')" "list_feedback, publish_report"
  expect "the Run's answer" "$(run_json solo "$RUN" | jq -r '.status.result.output')" "Report published: Weekly customer feedback"
fi

step "What happened"
cmd "hived --colony solo events $RUN"
hived --colony solo events "$RUN" | sed 's/^/  /'
ok "hiveD chapter done"
