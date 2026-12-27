# The vibeD stack demo

One agent run through vibeD, routeD, mindD, hiveD and StewarD, or any one of
them on its own. Released images only, nothing is built.

```bash
./demo.sh up all        # the connected story
./demo.sh up routed     # one project: routed, mindd, steward, hived or vibed
./demo.sh run routed    # again, without starting anything
./demo.sh down          # remove everything
```

The walkthrough, what you need and what is simplified:
<https://vibed.run/docs/getting-started/try-the-stack>.

**Demo only.** Passwords are public, and hiveD's Keeper holds your container
engine's socket.

| Path | What it is |
|---|---|
| `demo.sh`, `lib.sh` | start, run, remove; shared functions |
| `chapters/` | one script per project, and `all.sh` |
| `compose.yaml` | everything but vibeD; one profile per chapter |
| `config/` | routeD's rules, mindD's config, hiveD's manifests and tool credentials, vibeD's Helm values |
| `services/` | the scripted model, the feedback tool server and the StewarD proxy, which only opens StewarD's loopback listener (Python, standard library only) |
| `versions.env` | the releases it runs |

Every `✓` is a check that can fail. `.github/workflows/demo.yaml` runs all
chapters on Docker.

To develop the projects themselves, use [`testbed/stack`](../testbed/stack),
which builds them from source with Tilt.
