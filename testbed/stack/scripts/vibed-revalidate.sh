#!/usr/bin/env bash
# Make vibeD re-check its warm-pool images once the pools are Ready.
#
# vibed-controller validates each warm-pool image at startup and then every
# 2 minutes. On a fresh install (or when Tilt rolls the pools and the
# controller together) the startup pass runs before any pool pod is Ready, so
# every template is marked invalid and deploys fail with TemplateInvalid until
# the next pass. `make install-vibed` works around the same thing with a
# controller restart; so does this script, then it waits for a valid result.
set -euo pipefail
ctx="${KUBE_CONTEXT:-kind-vibed-stack}"
k() { kubectl --context "$ctx" "$@"; }

invalid() { # prints the templates currently marked invalid
  k -n vibed-apps get cm vibed-template-validation -o json 2>/dev/null |
    jq -r '.data // {} | to_entries[] | select((.value | fromjson | .valid) != true) | .key'
}

echo "waiting for warm-pool pods to be Ready"
k -n vibed-apps wait pod -l vibed.dev/template --for=condition=Ready --timeout=300s >/dev/null

bad=$(invalid || true)
if [[ -z "$bad" ]] && k -n vibed-apps get cm vibed-template-validation >/dev/null 2>&1; then
  echo "all warm-pool templates already valid"; exit 0
fi
echo "templates not yet valid: ${bad:-none recorded}; restarting vibed-controller to re-validate"
k -n vibed-system rollout restart deploy/vibed-controller >/dev/null
k -n vibed-system rollout status deploy/vibed-controller --timeout=120s >/dev/null
for _ in $(seq 1 30); do
  sleep 2
  bad=$(invalid || true)
  [[ -z "$bad" ]] && { echo "all warm-pool templates valid"; exit 0; }
done
echo "still invalid after re-validation: $bad" >&2
k -n vibed-apps get pods -l vibed.dev/template >&2
exit 1
