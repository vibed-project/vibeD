---
sidebar_position: 6
---

# Run agents in OpenShell

[OpenShell](https://github.com/ai-openshell/openshell) runs coding agents such as Claude Code or Codex inside a sandbox with a deny-by-default policy that the agent cannot change. It inspects MCP traffic and can allow or deny individual MCP tools. That makes it a good fit in front of vibeD: you decide which vibeD tools an agent may call, and the agent never sees your vibeD API key.

vibeD ships ready-made OpenShell files in [`examples/openshell/`](https://github.com/vibed-project/vibeD/tree/main/examples/openshell):

| File | What it allows |
|---|---|
| `policies/vibed-readonly.yaml` | `list_artifacts`, `get_artifact_status`, `get_artifact_logs`, `list_versions`, `list_share_links` |
| `policies/vibed-deployer.yaml` | Read-only, plus `deploy_artifact`, `update_artifact`, `rollback_artifact` |
| `policies/vibed-admin.yaml` | Deployer, plus `delete_artifact`, `create_share_link`, `revoke_share_link` |
| `profiles/vibed.yaml` | Provider profile that holds the vibeD API key |

User and department tools (`list_users`, `get_user`, `list_departments`, `create_department`) are denied in every preset. Every tool a preset doesn't allow is denied twice over: by `enforcement: enforce` and by an explicit `deny_rules` entry, so a more permissive policy layered on top cannot re-enable it.

The presets were written against OpenShell **v0.1.10**. OpenShell is still before 1.0, so check the [policy schema](https://docs.nvidia.com/openshell/latest/how-it-works/policies/schema) if you run a newer version.

## How it fits together

```text
 OpenShell sandbox                OpenShell supervisor                 vibeD
┌────────────────────────┐       ┌────────────────────────────┐       ┌───────┐
│ claude                 │       │ 1. MCP tool allowed?       │       │       │
│ VIBED_API_KEY=<opaque> │ ────► │ 2. swap placeholder → key  │ ────► │ /mcp  │
└────────────────────────┘       └────────────────────────────┘       └───────┘
```

1. The `vibed` provider holds your real API key. Inside the sandbox, `VIBED_API_KEY` contains only an opaque placeholder.
2. The agent calls vibeD's `/mcp` endpoint with `Authorization: Bearer $VIBED_API_KEY`.
3. OpenShell terminates TLS, reads the JSON-RPC body, and checks the MCP method and tool name against the policy.
4. Only if the call is allowed does it replace the placeholder with the real key and forward the request.

## 1. Prepare the files

Copy the preset you want and set your vibeD host:

```bash
cp examples/openshell/policies/vibed-deployer.yaml ./vibed-policy.yaml
sed -i.bak 's/vibed.example.com/vibed.your-company.com/' ./vibed-policy.yaml
```

Then check the two things that depend on your setup:

- **`binaries`.** OpenShell matches rules by the real path of the calling executable. The presets list `/usr/bin/claude` and `/usr/local/bin/claude`. If you run a different agent, or Claude Code lives somewhere else in your image, change the list.
- **Port.** The presets assume HTTPS on `443`. For a plain-HTTP dev instance, change `port` to match.

Validate the policy locally. This needs no gateway:

```bash
openshell policy lint ./vibed-policy.yaml
```

`openshell profile lint -f examples/openshell/profiles/vibed.yaml` checks the provider profile too, but it needs a gateway selected (`openshell gateway select <name>`).

## 2. Register the vibeD provider

```bash
export VIBED_API_KEY=vibed_sk_your_secret_key_here
openshell profile import -f examples/openshell/profiles/vibed.yaml
openshell provider create --name vibed --type vibed --credential VIBED_API_KEY
```

`--credential VIBED_API_KEY` reads the value from your shell, so the key doesn't end up in your shell history.

The presets bind the credential with `credential_binding: {provider: vibed}`. The provider instance must be called `vibed` and must be attached to the sandbox, otherwise OpenShell rejects the whole policy. If you named it differently, change `credential_binding.provider` in the policy.

:::note vibeD without auth
On a `make dev` instance with auth disabled, skip this step and delete the `credential_binding` block from the policy.
:::

## 3. Create the sandbox

Use an image that has your agent installed (the OpenShell default image doesn't). Attach your agent's own provider for model access as well as `vibed`:

```bash
openshell sandbox create --name vibed-agent \
  --from your-registry/claude-code-image:latest \
  --policy ./vibed-policy.yaml \
  --provider work-claude \
  --provider vibed \
  -- claude
```

Inside the sandbox, register vibeD as an MCP server. Use the variable, not the key: the shell expands it to the placeholder.

```bash
claude mcp add --transport http vibed https://vibed.your-company.com/mcp \
  --header "Authorization: Bearer ${VIBED_API_KEY}"
```

Or commit the [`.mcp.json` from the Claude Code guide](./connect-claude-code.md#share-it-with-the-team-via-mcpjson) to the repo the agent works in; it already reads `VIBED_API_KEY`.

## 4. Check it works

Ask the agent to deploy something, then try a tool the preset doesn't allow:

```text
> Deploy a page that says hello from OpenShell.
> Now delete that app.
```

With the deployer preset, the first prompt returns a URL and the delete is refused by OpenShell before it reaches vibeD. See the decisions in the sandbox log:

```bash
openshell logs vibed-agent --since 5m --source sandbox
```

## Changing the policy later

Network policy can be changed on a running sandbox. MCP rules must be applied with `policy set`; `policy update` cannot create them:

```bash
openshell policy set vibed-agent --policy ./vibed-policy.yaml --wait
```

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `403 mcp_protocol_version_not_allowed` | The client uses an MCP revision not listed in `mcp.versions`. Add it. Clients that send no `MCP-Protocol-Version` header count as `2025-03-26`. |
| `400` on `deploy_artifact` or `update_artifact` | The request body is bigger than `mcp.max_body_bytes`. The deployer and admin presets allow 64 MiB, sized for vibeD's default 50 MB `limits.maxTotalFileSize`. Keep the two in step. |
| `403 credential_endpoint_mismatch` | The placeholder was sent somewhere other than the bound endpoint, or in a header other than `Authorization`. Check `host`, `port` and `path` in the policy. |
| TLS errors from the agent | OpenShell terminates TLS with a per-sandbox CA, published through `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS` and similar variables. A client that pins certificates or ignores those variables can't connect. |
| Every call is allowed, even denied tools | `enforcement` is missing or set to `audit`, which only logs. The presets set `enforce`. |

## Air-gapped installs

OpenShell sends anonymous telemetry by default. For an air-gapped vibeD install, turn it off where you run the OpenShell CLI and gateway:

```bash
export OPENSHELL_TELEMETRY_ENABLED=false
```

## Limits

- The OpenShell policy prover (`openshell-prover`) can't prove MCP rules yet; it reports them as `unsupported`. Use `openshell policy lint` for these presets.
- Tool arguments are not inspected. A preset can allow `deploy_artifact`, but it can't restrict which app name or files the agent sends. vibeD's own [authorization](../configuration/authentication.md) and [policy gate](../extending/policy-and-metering.md) still apply to every call.
