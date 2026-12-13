import React from 'react';
import Layout from '@theme/Layout';
import Link from '@docusaurus/Link';
import useBaseUrl from '@docusaurus/useBaseUrl';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import useBrokenLinks from '@docusaurus/useBrokenLinks';
import StackDiagram from '@site/src/components/StackDiagram';
import styles from './index.module.css';

// One entry per project. Bump `status` when a project cuts a release.
const PROJECTS = [
  {
    id: 'vibed',
    name: 'vibeD',
    role: 'Sandboxes',
    accent: 'var(--stack-vibed)',
    logo: '/img/vibed-logo.webp',
    status: 'v0.7.0',
    docs: '/docs/',
    repo: 'vibeD',
    body: 'An AI agent deploys a small web app over MCP and gets a URL back in seconds. Each app runs in a hardware-isolated sandbox on your own Kubernetes cluster.',
  },
  {
    id: 'hived',
    name: 'hiveD',
    role: 'Agent control plane',
    accent: 'var(--stack-hived)',
    logo: '/img/stack/hived-logo.png',
    status: 'v0.2.0, pre-alpha',
    docs: '/hived/',
    repo: 'hiveD',
    body: 'Defines, schedules, governs and observes AI agents per tenant (a Colony). Each run lives in its own sandbox, a Cell, with scoped memory in mindD. Cells run in local Docker today; vibeD Cells are next.',
  },
  {
    id: 'mindd',
    name: 'mindD',
    role: 'Agent memory',
    accent: 'var(--stack-mindd)',
    logo: '/img/stack/mindd-logo.png',
    status: 'v0.3.0',
    docs: '/mindd/',
    repo: 'mindD',
    body: 'A framework-agnostic memory sidecar. Agents use one gRPC API for kv, episodic, semantic, artifact, lease and graph memory over pluggable backends.',
  },
  {
    id: 'routed',
    name: 'routeD',
    role: 'Model routing',
    accent: 'var(--stack-routed)',
    logo: '/img/stack/routed-logo.png',
    status: 'v0.1.6',
    docs: '/routed/',
    repo: 'routeD',
    body: 'A Kubernetes-native semantic router that decides which model serves a request. Data sovereignty and cost come first, and every decision is explained. Works in front of any OpenAI-compatible gateway.',
  },
  {
    id: 'steward',
    name: 'StewarD',
    role: 'Profile and consent',
    accent: 'var(--stack-steward)',
    logo: '/img/stack/steward-logo.png',
    status: 'pre-alpha',
    docs: '/steward/',
    repo: 'StewarD',
    body: 'A user-owned profile and consent layer for AI agents. You state once how agents should work with you and what they must never do; every agent read is approved and recorded in a hash-chained ledger.',
  },
];

function Hero() {
  return (
    <header className={styles.hero}>
      <div className="container">
        <img src={useBaseUrl('/img/vibed-logo.webp')} alt="vibeD logo" className={styles.heroLogo} />
        <h1 className={styles.heroTitle}>The vibeD project</h1>
        <p className={styles.heroTagline}>
          Five open-source projects for running AI agents and the apps they build on infrastructure
          you control. Use one on its own, or run them together.
        </p>
        <div className={styles.buttons}>
          <Link className="button button--primary button--lg" to="#stack">
            See how it fits together
          </Link>
          <Link className="button button--secondary button--lg" to="/docs/getting-started/installation">
            Install vibeD
          </Link>
        </div>
      </div>
    </header>
  );
}

function ProjectCard({p}) {
  // Vendored projects link to their landing page as computed in
  // docusaurus.config.js (customFields.stackHome).
  const home = useDocusaurusContext().siteConfig.customFields.stackHome[p.id];
  const logo = useBaseUrl(p.logo || '');
  return (
    <div className={styles.card} style={{'--card-accent': p.accent}}>
      <div className={styles.cardHead}>
        {p.logo && <img src={logo} alt="" className={styles.cardLogo} />}
        <h3 className={styles.cardName}>{p.name}</h3>
      </div>
      <div className={styles.cardRole}>{p.role}</div>
      <p className={styles.cardBody}>{p.body}</p>
      <div>
        <span className={styles.status}>{p.status}</span>
      </div>
      <div className={styles.cardLinks}>
        <Link to={home || p.docs}>Docs</Link>
        <Link href={`https://github.com/vibed-project/${p.repo}`}>GitHub</Link>
      </div>
    </div>
  );
}

function Stack() {
  // Register the anchor so the footer's /#stack link passes the link check.
  useBrokenLinks().collectAnchor('stack');
  return (
    <section id="stack" className={styles.section}>
      <div className="container">
        <h2 className={styles.sectionTitle}>How the five fit together</h2>
        <p className={styles.sectionLead}>
          vibeD runs untrusted code in isolated sandboxes. hiveD decides which agents run, where,
          and under which policy. mindD gives those agents durable memory. routeD picks the model
          for each call. StewarD holds each user's profile and consent, and hands agents only what
          the user granted. Every project works on its own and talks to the others only through
          documented APIs, so you can swap any of them out.
        </p>
        <StackDiagram />
        <p className={styles.sectionLead} style={{marginTop: '2.5rem', marginBottom: 0}}>
          Want to see them work? One command builds all five on a local kind cluster and runs a
          short demo: routeD picking and blocking models, mindD enforcing capability tokens, hiveD
          storing agents and Runs, StewarD handing an agent only what the user granted, and vibeD
          publishing the results as an app.
        </p>
        <div className={styles.buttons}>
          <Link className="button button--secondary button--lg" to="/docs/getting-started/try-the-stack">
            Try the whole stack
          </Link>
        </div>
      </div>
    </section>
  );
}

function Projects() {
  return (
    <section className={styles.sectionAlt}>
      <div className="container">
        <h2 className={styles.sectionTitle}>The projects</h2>
        <p className={styles.sectionLead}>
          Each project has its own repository, releases and documentation. All five sets of docs
          are on this site, one tab per project.
        </p>
        <div className={styles.cards}>
          {PROJECTS.map((p) => (
            <ProjectCard key={p.id} p={p} />
          ))}
        </div>
      </div>
    </section>
  );
}

function Flow() {
  const step = (accent) => ({'--step-accent': accent});
  return (
    <section className={styles.section}>
      <div className="container">
        <h2 className={styles.sectionTitle}>One agent run, end to end</h2>
        <p className={styles.sectionLead}>
          On hiveD's main branch (not released yet) a Run already goes end to end, with mindD for
          its memory. Two pieces are still missing: Cells run as local Docker containers until the
          vibeD Executor lands in hiveD's next milestone, and routeD is not wired in (see the{' '}
          <Link to="/hived/roadmap">hiveD roadmap</Link>).
        </p>
        <ol className={styles.steps}>
          <li style={step('var(--stack-hived)')}>
            <strong>Define.</strong> A team applies a Colony, an Agent and a Run to the hiveD
            Keeper. The Keeper stores them and its Scheduler picks the Run up.
          </li>
          <li style={step('var(--stack-vibed)')}>
            <strong>Isolate.</strong> The Scheduler asks an Executor for a Cell and the hiveD Drone
            starts in it. Today that is a hardened local Docker container; with the vibeD Executor
            it becomes a warm vibeD sandbox with egress denied by default.
          </li>
          <li style={step('var(--stack-mindd)')}>
            <strong>Remember.</strong> The Drone saves a checkpoint to mindD after every model
            reply, with a capability token scoped to its Colony, so a Run resumes in a new Cell if
            its Cell is lost.
          </li>
          <li style={step('var(--stack-routed)')}>
            <strong>Route.</strong> Model calls go through the Keeper's Model Gateway, which keeps
            the provider keys and speaks OpenAI-compatible HTTP to your LLM gateway or model server.
            Put routeD in front, and it classifies each call, applies data-class, jurisdiction and
            cost constraints, and picks the model.
          </li>
          <li style={step('var(--stack-hived)')}>
            <strong>Observe.</strong> The Keeper records the Run's events in its append-only log
            and <code>hived logs</code> shows the Cell's output. routeD explains every routing
            decision in an OpenTelemetry span.
          </li>
        </ol>
      </div>
    </section>
  );
}

function VibedSpotlight() {
  const video = useBaseUrl('/video/vibeD-0.3.1-example.mp4');
  return (
    <section className={styles.sectionAlt}>
      <div className="container">
        <h2 className={styles.sectionTitle}>vibeD in action</h2>
        <p className={styles.sectionLead}>
          An AI coding tool deploys an app through vibeD's MCP tools and hands back a URL.
        </p>
        <video controls preload="metadata" className={styles.video}>
          <source src={video} type="video/mp4" />
          Your browser can't play this video. <a href={video}>Download the demo</a>.
        </video>
        <div className={styles.features}>
          <div>
            <h3>MCP native</h3>
            <p>
              Deployment tools over the Model Context Protocol. Any AI coding tool (Claude, Codex,
              Cursor, Gemini) can deploy straight to your infrastructure.
            </p>
          </div>
          <div>
            <h3>Two lanes, picked for you</h3>
            <p>
              A deterministic classifier sends each upload to the fast lane (workerd V8 isolates or
              a Caddy static-file sandbox) or the general lane (Kata + Firecracker microVM) for hardware-grade
              isolation.
            </p>
          </div>
          <div>
            <h3>No build on the deploy path</h3>
            <p>
              Source goes into a pre-booted, warm sandbox and starts in seconds. CI builds template
              images when templates change, never per deploy.
            </p>
          </div>
        </div>
        <div className={styles.buttons}>
          <Link className="button button--primary button--lg" to="/docs">
            vibeD docs
          </Link>
          <Link className="button button--secondary button--lg" to="/docs/how-tos">
            Connect your AI agent
          </Link>
        </div>
      </div>
    </section>
  );
}

export default function Home() {
  return (
    <Layout
      title="Sandboxes, agents, memory and model routing"
      description="vibeD, hiveD, mindD, routeD and StewarD: an open, self-hosted stack for running AI agents and the apps they build.">
      <Hero />
      <main>
        <Stack />
        <Projects />
        <Flow />
        <VibedSpotlight />
      </main>
    </Layout>
  );
}
