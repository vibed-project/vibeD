---
slug: december-releases
title: "Four Releases, One Stack: vibeD v0.8.0, hiveD v0.4.0, routeD v0.1.8 and StewarD v0.1.0"
authors: [vibed-team]
tags: [release]
draft: false
---

Our last post was about one project. This one is about four, because that is what the project has become: vibeD runs the sandboxes, hiveD runs the agents, routeD picks their models, mindD remembers for them, and StewarD, new in this round, decides what they may know about you.

Four of the five ship this week. vibeD v0.8.0 lets an app call a paid API without ever holding the key. hiveD v0.4.0 makes its Policies mean something: refused tools stay refused, and risky calls wait for a human. routeD v0.1.8 reloads its certificates without a restart and can run dedicated PII and injection models. And StewarD has its first release.

<!-- truncate -->

## vibeD v0.8.0: the key the app never sees

Vibe-coded apps want to call things. A weather widget wants a weather API, a dashboard wants a payment provider's reporting endpoint. Each of those needs a key, and until now the only way to get one into the app was to give it to the app: in the code, in an environment variable, in a file. The app is code a model wrote a minute ago, running in a sandbox precisely because nobody has read it. Handing it a live credential undoes a good part of that.

v0.8.0 adds **egress credential injection** (alpha, off by default). An app declares which host it calls, which header carries the key and which secret to use, through the deploy API or the `deploy_artifact` MCP tool. The sandbox only ever sees a placeholder. On the way out, the Envoy egress gateway puts the real secret into that header. A reference has to match a prefix the operator allowed, a missing secret fails closed with a `403`, and every use is audited without the value. TLS is terminated only for the hosts an app declared credentials for, with certificates from a new egress CA that every warm-pool sandbox trusts. The details are in [Egress control](/docs/configuration/egress-control#egress-credentials-alpha).

The rest of the release is about apps that keep working after something else changes:

- **Source references no longer expire.** With the `s3` backend, vibeD used to store a pre-signed URL valid for 15 minutes as the app's source. A re-inject, a replaced pod, a resume or a rollback after that failed. Apps now store `s3://bucket/key`, and the controller signs a fresh URL each time it hands the source out. The `s3` backend also works with any S3-compatible store now, tested against SeaweedFS and VersityGW.
- **Apps survive restarts.** After a Caddy restart every app answered 404 until it was redeployed. The router now restores missing routes at startup and every 30 seconds, and the fast lane restores its workers the same way.
- **Redeploys no longer take an app offline**, and an app is Ready only once its process accepts connections, so the first requests after Ready no longer hit a closed port.
- **Fresh installs no longer fail the first apps.** A warm pool that is still starting is now pending, not invalid.

Two changes to how vibeD is put together: static sites are served by Caddy instead of nginx (the template is now called `static`; the old name keeps working as an alias), and the Helm chart can create Gateway API routes, with Envoy Gateway as the recommended implementation now that ingress-nginx is retired. See [Gateway API](/docs/deployment/gateway-api).

Releases are now signed with cosign: every image, the Helm chart and a `SHA256SUMS` file. [Verifying signatures](/docs/deployment/production-guide#verifying-signatures) shows how to check them.

**Upgrading:** move Helm overrides from `warmPools.static-nginx` to `warmPools.static`; with the `s3` backend, the controller now needs the S3 credentials too; suspended apps report `suspended` instead of `running`; deploy inputs the server used to ignore (`language`, `target`, `port`, `secret_refs`) are now errors. Behind Envoy Gateway, set `gateway.timeouts.request: 0s`, or MCP sessions are cut after 15 seconds. The full list is in the changelog.

## hiveD v0.4.0: a Policy that holds

hiveD v0.3 completed its first milestone: a Run goes end to end, from `hived apply` to a Drone in a Cell that asks a model, calls tools and saves a checkpoint to mindD after every step, so a lost Cell resumes somewhere else. v0.3 also introduced the `Policy` resource. The Keeper stored and validated it, and then did nothing with it.

v0.4.0 enforces it. When the Scheduler first schedules a Run, it copies every Policy that governs it (its Colony's, its AgentVersion's and, for a child Run, its parent's) into the Run, and every later check reads that copy. The Tool Broker leaves denied tools out of the list the agent sees and refuses calls to them. The Model Gateway refuses denied models. Limits the AgentVersion leaves open get the Policies' ceilings. Each refusal is a `PolicyDenied` Event that names the Policy, so "why did my agent stop?" has an answer in `hived events`.

The more interesting half is **approval gates**. A Policy can say that some tool calls need a person: anything `destructive`, say, or anything that costs money. When the agent makes such a call, the Tool Broker records it with its arguments and does not send it. The Run waits in `WAITING_FOR_APPROVAL` until an operator runs `hived approve` (the call is sent once) or `hived approve --deny --reason "..."` (the model gets the reason, and nothing is sent). If nobody decides before the deadline, the approval expires.

The part we cared about most is what happens when something breaks while a call waits. Kill the Cell, restart the Keeper: the call is still held, and the decision still applies when it comes. Both cases are acceptance tests in CI, next to a denied tool, a denied model, an approved call and a denied one.

**Upgrading:** run the Keeper and the Drone of the same version. A Tool's `riskClass` must now be `read`, `write`, `destructive`, `external-money` or empty, and a Tool without one counts as `destructive`. Policies you stored with v0.3 are enforced from now on, so read them before you upgrade a Keeper with Runs in flight.

What is left of M2 is the vibeD Executor, which runs Cells as vibeD sandboxes instead of local Docker containers. It needs vibeD to run a workload to completion and report its exit, which vibeD does not do yet. See the [hiveD roadmap](/hived/roadmap).

## routeD v0.1.8: rotation without a restart

routeD's operator and routers talk over mutual TLS, and its admission webhook serves TLS to the API server. Certificates expire. Until now a renewal only took effect when the pods restarted, and our own documented way to rotate the webhook certificate left the operator serving the old one against the new CA bundle until somebody restarted it.

v0.1.8 re-reads the certificates when the files change. The operator checks its TLS directory at most every five seconds and uses the new files for new connections; the router reloads its client certificate on every reconnect. cert-manager renewals and CA rotations now apply once the kubelet updates the mounted Secret. A rotation that cannot be loaded keeps the previous certificates and logs a warning, instead of breaking the connection.

The second addition: `RouterProfile` security detectors can load **dedicated PII and prompt-injection models**, in the Hugging Face ONNX export convention. They can only add findings to the built-in heuristics, never remove them: entities merge, and the risk score is the maximum of both. They need a router built with the `onnx` feature. That build was broken since an `ort` update on December 6; it compiles again, and CI now builds and tests it.

v0.1.7, released a few hours earlier, added opt-in rotation for the feedback journal, a PodDisruptionBudget and scheduling values for the operator, and replaced the unmaintained YAML parser underneath the policy compiler with a pure-Rust one. Every documented policy compiles to a byte-identical snapshot. See [Operations](/routed/operations).

## StewarD v0.1.0: your profile, your rules, your ledger

Every agent you use asks the same questions. How do you like your answers, what are you working on, what must it never do. You answer them again for every tool, and each tool keeps its own copy, which you cannot see, correct or take back.

StewarD keeps one profile per person: how agents should work for you, what you expect of them, and what they must never do. Agents get it over MCP, but only agents you approved, and only the parts your grant to that agent covers. A restricted entry stays out unless the grant says otherwise. An agent that has learned something new can suggest a change; nothing changes until you accept it. And every read, every refusal and every outcome check goes into a hash-chained ledger that you can verify, offline if you like.

It runs on your machine (local mode, SQLite) or as a shared service for an organization: Postgres, OIDC sign-in, organization and team entries, a Helm chart. Your data goes with you: export it, import it into another StewarD, forget a single entry with every version of it, or erase your account.

v0.1.0 is the first release: `stewardd` binaries for Linux and macOS and a signed container image. [Install](/steward/install) shows both, and the [introduction](/steward/) walks through the whole idea.

Not in it yet: several people sharing one hiveD agent. A hiveD Run token says which agent is running but not which person it is running for, so today one bound hiveD agent reads one person's profile. We have proposed an `onBehalfOf` claim to hiveD; once it lands, a shared agent can read the profile of whoever started the Run.

## mindD: next

mindD has no release this week, but its next one will be its biggest. Everything since v0.3.0 is on `main`: `mindd-ingest` pulls documents from a directory, an S3 bucket, a git repository or a push endpoint, extracts text from Markdown, HTML, PDF, Word and PowerPoint, and stores it with its lineage; `mindd-context` answers Recall across every memory lane and serves it over MCP. The [context plane docs](/mindd/ops/context) describe it already.

## Try all of it at once

The fastest way to see the five together is the demo: one command starts the released images and takes one agent run through all of them, and every project also has a chapter that runs alone. [Try the stack](/docs/getting-started/try-the-stack) explains every step and what it proves.

As always, the changelogs have the complete lists, and issues and pull requests are welcome in every repository.
