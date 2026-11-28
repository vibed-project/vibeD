# vibeD presets for OpenShell

Least-privilege [OpenShell](https://github.com/ai-openshell/openshell) sandbox
policies for agents that call vibeD's MCP server, plus a provider profile that
keeps the vibeD API key out of the sandbox.

| File | Allows |
|---|---|
| `policies/vibed-readonly.yaml` | list, status, logs, versions, list share links |
| `policies/vibed-deployer.yaml` | read-only + deploy, update, rollback |
| `policies/vibed-admin.yaml` | deployer + delete, create/revoke share links |
| `profiles/vibed.yaml` | endpointless provider profile for `VIBED_API_KEY` |

User and department tools are denied in every preset.

Written against OpenShell v0.1.10. Setup guide:
https://vibed.run/docs/how-tos/run-agents-in-openshell

A Go test (`internal/mcp/openshell_presets_test.go`) fails if a preset names a
tool vibeD doesn't have, or if vibeD gains a tool that a preset neither allows
nor denies. When you add an MCP tool, decide which presets get it.
