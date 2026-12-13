import React from 'react';
import useBaseUrl from '@docusaurus/useBaseUrl';
import styles from './StackDiagram.module.css';

// High-level architecture of the five projects. Edge styles carry status, and
// the legend under the drawing spells it out:
//   solid  = works today (on main, possibly not released yet)
//   dashed = designed: the contract is written down in an ADR, code pending
//   dotted = composable: standard interfaces, no project-specific wiring yet
// Keep this honest when a release changes what is wired. Open items when this
// was last checked: the vibeD Executor (hiveD ADR-0003, hiveD M2) and hiveD
// sending its run tokens to StewarD (StewarD ADR-0015, built on StewarD's
// side only). routeD has no hiveD-specific wiring.

function Box({x, y, w, h, tone, title, logo, lines = [], dim}) {
  const logoSize = logo ? 28 : 0;
  return (
    <g className={`${styles.box} ${tone ? styles[tone] : ''} ${dim ? styles.dim : ''}`}>
      <rect x={x} y={y} width={w} height={h} rx={10} />
      {logo && <image href={logo} x={x + 14} y={y + 13} width={logoSize} height={logoSize} />}
      <text className={styles.title} x={x + 14 + (logo ? logoSize + 10 : 0)} y={y + 32}>
        {title}
      </text>
      {lines.map((line, i) => (
        <text key={i} className={styles.line} x={x + 14} y={y + 60 + i * 18}>
          {line}
        </text>
      ))}
    </g>
  );
}

function Edge({d, kind, label, lx, ly, anchor = 'middle'}) {
  return (
    <g className={styles.edge}>
      <path d={d} className={styles[kind]} markerEnd="url(#stack-arrow)" />
      {label &&
        [].concat(label).map((l, i) => (
          <text key={i} className={styles.edgeLabel} x={lx} y={ly + i * 14} textAnchor={anchor}>
            {l}
          </text>
        ))}
    </g>
  );
}

export default function StackDiagram() {
  const logo = {
    vibed: useBaseUrl('/img/vibed-logo.webp'),
    hived: useBaseUrl('/img/stack/hived-logo.png'),
    mindd: useBaseUrl('/img/stack/mindd-logo.png'),
    routed: useBaseUrl('/img/stack/routed-logo.png'),
    steward: useBaseUrl('/img/stack/steward-logo.png'),
  };

  return (
    <figure className={styles.figure}>
      <div className={styles.scroll}>
        <svg
          viewBox="0 0 1000 810"
          className={styles.svg}
          role="img"
          aria-labelledby="stack-title stack-desc">
          <title id="stack-title">How vibeD, hiveD, mindD, routeD and StewarD fit together</title>
          <desc id="stack-desc">
            AI coding tools deploy apps into vibeD sandboxes over MCP, and read the user's profile
            from StewarD over MCP under the grants the user set. Operators define agents in hiveD,
            whose Keeper schedules each Run into a Cell, gives its Drone memory in mindD and sends
            its model calls to any OpenAI-compatible endpoint. Running Cells in vibeD, letting hiveD
            Runs read StewarD profiles, and routing hiveD's model calls through routeD are designed
            or composable but not wired yet.
          </desc>
          <defs>
            <marker
              id="stack-arrow"
              viewBox="0 0 10 10"
              refX="9"
              refY="5"
              markerWidth="7"
              markerHeight="7"
              orient="auto-start-reverse">
              <path d="M0,0 L10,5 L0,10 z" className={styles.arrowHead} />
            </marker>
          </defs>

          {/* Who uses the stack */}
          <Box x={40} y={20} w={280} h={64} dim title="AI coding tools" />
          <text className={styles.line} x={54} y={72}>
            Claude, Codex, Cursor, any MCP client
          </text>
          <Box x={360} y={20} w={240} h={64} dim title="Users" />
          <text className={styles.line} x={374} y={72}>
            own their profile and grants
          </text>
          <Box x={680} y={20} w={280} h={64} dim title="Teams and operators" />
          <text className={styles.line} x={694} y={72}>
            hived CLI or the Keeper's API
          </text>

          {/* StewarD and hiveD */}
          <Box
            x={360}
            y={140}
            w={240}
            h={120}
            tone="steward"
            logo={logo.steward}
            title="StewarD"
            lines={['user-owned profile and consent', 'grants per agent, every read in', 'a hash-chained ledger']}
          />
          <Box
            x={680}
            y={140}
            w={280}
            h={160}
            tone="hived"
            logo={logo.hived}
            title="hiveD"
            lines={[
              'Keeper: Scheduler, Model Gateway,',
              'Tool Broker for MCP tools',
              'Drone: the agent loop in each Cell',
              'Cells today: local Docker',
            ]}
          />

          {/* vibeD: the sandboxes everything runs in */}
          <g className={`${styles.box} ${styles.vibed} ${styles.container}`}>
            <rect x={40} y={340} width={560} height={250} rx={14} />
          </g>
          <image href={logo.vibed} x={56} y={352} width={30} height={30} />
          <text className={`${styles.title} ${styles.vibedText}`} x={96} y={373}>
            vibeD
          </text>
          <text className={styles.line} x={160} y={373}>
            isolated sandboxes on your Kubernetes
          </text>
          <Box
            x={60}
            y={400}
            w={250}
            h={110}
            tone="vibed"
            title="App sandbox"
            lines={['a vibe-coded web app', 'fast lane: workerd or Caddy', 'general: Kata + Firecracker']}
          />
          <Box
            x={330}
            y={400}
            w={250}
            h={110}
            tone="hived"
            title="Cell (planned)"
            lines={['one attempt of a hiveD Run', 'hived-drone + agent code', 'egress allow-list per app']}
          />
          <text className={styles.caption} x={320} y={545} textAnchor="middle">
            warm pools of pre-booted sandboxes, no image build on deploy,
          </text>
          <text className={styles.caption} x={320} y={563} textAnchor="middle">
            a URL per app, quotas, audit log and egress policy
          </text>

          {/* mindD */}
          <Box
            x={740}
            y={400}
            w={220}
            h={110}
            tone="mindd"
            logo={logo.mindd}
            title="mindD"
            lines={['memory sidecar for agents', 'kv, episodic, semantic, artifact,', 'lease and graph over gRPC']}
          />

          {/* Model path */}
          <Box
            x={40}
            y={650}
            w={260}
            h={92}
            tone="routed"
            logo={logo.routed}
            title="routeD"
            lines={['decides which model serves it:', 'sovereignty and cost first']}
          />
          <Box
            x={360}
            y={650}
            w={270}
            h={92}
            dim
            title="LLM gateway"
            lines={['LiteLLM, Envoy AI Gateway,', 'agentgateway, Kong']}
          />
          <Box
            x={700}
            y={650}
            w={260}
            h={92}
            dim
            title="Models"
            lines={['hosted providers or', 'self-hosted (vLLM, Ollama)']}
          />

          {/* Edges */}
          <Edge d="M170,84 L170,338" kind="solid" label="deploy via MCP" lx={180} ly={318} anchor="start" />
          <Edge
            d="M290,84 L290,200 L358,200"
            kind="solid"
            label={['read profile,', 'propose changes', '(MCP)']}
            lx={282}
            ly={120}
            anchor="end"
          />
          <Edge d="M480,84 L480,138" kind="solid" label="entries, grants" lx={490} ly={116} anchor="start" />
          <Edge d="M760,84 L760,138" kind="solid" label="apply Colony, Agent, Run" lx={770} ly={116} anchor="start" />
          <Edge
            d="M678,215 L602,215"
            kind="dashed"
            label={['Runs read', 'profiles']}
            lx={640}
            ly={190}
          />
          <Edge
            d="M678,280 L520,280 L520,398"
            kind="dashed"
            label={['provisions Cells', '(vibeD Executor)']}
            lx={600}
            ly={298}
          />
          <Edge
            d="M850,300 L850,398"
            kind="solid"
            label={['Drone memory:', 'checkpoints,', 'kv, episodic']}
            lx={860}
            ly={336}
            anchor="start"
          />
          <Edge
            d="M710,300 L710,620 L495,620 L495,648"
            kind="solid"
            label="model calls (OpenAI-compatible)"
            lx={590}
            ly={612}
          />
          <Edge d="M495,620 L170,620 L170,648" kind="dotted" label="or through routeD" lx={330} ly={612} />
          <Edge d="M300,696 L358,696" kind="solid" label="routes" lx={329} ly={688} />
          <Edge d="M630,696 L698,696" kind="solid" label="calls" lx={664} ly={688} />

          {/* Legend */}
          <g className={styles.legend}>
            <path d="M40,788 L80,788" className={styles.solid} />
            <text x={88} y={792}>works today</text>
            <path d="M210,788 L250,788" className={styles.dashed} />
            <text x={258} y={792}>designed, contract in an ADR, not built yet</text>
            <path d="M560,788 L600,788" className={styles.dotted} />
            <text x={608} y={792}>composable over standard APIs, not wired yet</text>
          </g>
        </svg>
      </div>
    </figure>
  );
}
