# The vibeD stack demo

One agent run through vibeD, routeD, mindD, hiveD and StewarD, or any one of
them on its own. Released images only, nothing is built.

```bash
./demo.sh up all        # the connected story
./demo.sh up routed     # one project: routed, mindd, steward, hived or vibed
./demo.sh up identity   # Run tokens across the stack (below)
./demo.sh run routed    # again, without starting anything
./demo.sh down          # remove everything
```

## The identity chapter

`./demo.sh up identity` shows how the projects tell each other which Run is
calling (vibeD ADR-0003). It is not part of `all`.

- hiveD's Keeper runs a Run's Cell as a vibeD job. It signs its own token
  for vibeD, and vibeD trusts the hive's public key.
- routeD answers a model call with the Run's token and refuses one without
  a token (401).
- StewarD in shared mode gives Ada's profile to a token for StewarD and
  refuses a token for routeD. Ada signs in through a demo sign-in service
  (`services/idp.py`).

It needs kind, kubectl and helm, and more memory than `vibed` alone: it adds
vibeD's egress proxy, a second Keeper, mindD and StewarD with Postgres. The
first start pulls more images and takes a few minutes. It installs vibeD with API keys on and jobs on, so run
`./demo.sh up vibed` or `./demo.sh up all` again afterwards to get the open
vibeD back. SPIFFE, a policy decision point and OIDC for operators are not in
it: [the end-to-end test](https://vibed.run/docs/development/auth-e2e)
covers them.

The walkthrough, what you need and what is simplified:
<https://vibed.run/docs/getting-started/try-the-stack>.

**Demo only.** Passwords are public, and hiveD's Keeper holds your container
engine's socket.

| Path | What it is |
|---|---|
| `demo.sh`, `lib.sh` | start, run, remove; shared functions |
| `chapters/` | one script per project, `all.sh` and `identity.sh` |
| `compose.yaml` | everything but vibeD; one profile per chapter |
| `config/` | routeD's rules, mindD's config, hiveD's manifests and tool credentials, vibeD's Helm values (`vibed-identity.yaml` for the identity chapter) |
| `services/` | the scripted model, the feedback tool server and the StewarD proxy, which only opens StewarD's loopback listener; for the identity chapter a sign-in service and a Run token signer (Python, standard library only) |
| `versions.env` | the releases it runs |

Every `✓` is a check that can fail. `.github/workflows/demo.yaml` runs all
chapters on Docker.

To develop the projects themselves, use [`testbed/stack`](../testbed/stack),
which builds them from source with Tilt.
