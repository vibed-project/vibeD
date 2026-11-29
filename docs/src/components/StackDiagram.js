import React from 'react';
import useBaseUrl from '@docusaurus/useBaseUrl';
import styles from './StackDiagram.module.css';

// High-level architecture of the four projects. Edge styles carry status, and
// the legend under the drawing spells it out, because most of the wiring
// between the projects is designed but not built yet:
//   solid  = works today
//   dashed = designed: the contract is written down in an ADR, code pending
//   dotted = composable: standard interfaces, no project-specific wiring yet
// Keep this honest when a release changes what is wired (hiveD ADR-0003 is
// the vibeD Executor, ADR-0004 the mindD integration).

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
  };

  return (
    <figure className={styles.figure}>
      <div className={styles.scroll}>
        <svg
          viewBox="0 0 1000 640"
          className={styles.svg}
          role="img"
          aria-labelledby="stack-title stack-desc">
          <title id="stack-title">How vibeD, hiveD, mindD and routeD fit together</title>
          <desc id="stack-desc">
            AI coding tools deploy apps into vibeD sandboxes over MCP. Operators define agents in
            hiveD, which is designed to run each agent in a vibeD sandbox called a Cell and to give
            it scoped memory in mindD. The agent's model calls can go through routeD, which picks
            the model, and on to any OpenAI-compatible LLM gateway.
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
          <Box x={40} y={20} w={300} h={64} dim title="AI coding tools" />
          <text className={styles.line} x={54} y={72}>
            Claude, Codex, Cursor, any MCP client
          </text>
          <Box x={640} y={20} w={320} h={64} dim title="Teams and operators" />
          <text className={styles.line} x={654} y={72}>
            hived CLI or the Keeper's gRPC API
          </text>

          {/* vibeD: the sandboxes everything runs in */}
          <g className={`${styles.box} ${styles.vibed} ${styles.container}`}>
            <rect x={40} y={140} width={500} height={270} rx={14} />
          </g>
          <image href={logo.vibed} x={56} y={152} width={30} height={30} />
          <text className={`${styles.title} ${styles.vibedText}`} x={96} y={173}>
            vibeD
          </text>
          <text className={styles.line} x={160} y={173}>
            isolated sandboxes on your Kubernetes
          </text>
          <Box
            x={60}
            y={200}
            w={220}
            h={110}
            tone="vibed"
            title="App sandbox"
            lines={['a vibe-coded web app', 'fast lane: workerd or nginx', 'general: Kata + Firecracker']}
          />
          <Box
            x={300}
            y={200}
            w={220}
            h={110}
            tone="hived"
            title="Cell"
            lines={['one hiveD agent run', 'hived-drone + agent code', 'deny-by-default egress']}
          />
          <text className={styles.caption} x={290} y={345} textAnchor="middle">
            warm pools of pre-booted sandboxes, no image build on deploy,
          </text>
          <text className={styles.caption} x={290} y={363} textAnchor="middle">
            a URL per app, quotas, audit log and egress policy
          </text>

          {/* hiveD and mindD */}
          <Box
            x={640}
            y={140}
            w={320}
            h={110}
            tone="hived"
            logo={logo.hived}
            title="hiveD"
            lines={['agent control plane (the Keeper)', 'defines, schedules, governs and', 'observes agents per Colony']}
          />
          <Box
            x={640}
            y={300}
            w={320}
            h={110}
            tone="mindd"
            logo={logo.mindd}
            title="mindD"
            lines={['memory sidecar for agents', 'kv, episodic, semantic, artifact,', 'lease and graph blocks over gRPC']}
          />

          {/* Model path */}
          <Box
            x={40}
            y={490}
            w={270}
            h={92}
            tone="routed"
            logo={logo.routed}
            title="routeD"
            lines={['decides which model serves it:', 'sovereignty and cost first']}
          />
          <Box
            x={370}
            y={490}
            w={270}
            h={92}
            dim
            title="LLM gateway"
            lines={['LiteLLM, Envoy AI Gateway,', 'agentgateway, Kong']}
          />
          <Box
            x={700}
            y={490}
            w={260}
            h={92}
            dim
            title="Models"
            lines={['hosted providers or', 'self-hosted (vLLM, Ollama)']}
          />

          {/* Edges */}
          <Edge d="M190,84 L190,138" kind="solid" label="deploy via MCP" lx={202} ly={116} anchor="start" />
          <Edge d="M800,84 L800,138" kind="solid" label="apply Colony, Agent, Run" lx={812} ly={116} anchor="start" />
          <Edge d="M640,225 L522,225" kind="dashed" label={['provisions', 'Cells']} lx={580} ly={204} />
          <Edge d="M800,250 L800,298" kind="dashed" label="scoped memory tokens" lx={812} ly={279} anchor="start" />
          <Edge d="M520,285 L585,285 L585,355 L638,355" kind="dashed" label={['memory', 'ops']} lx={612} ly={322} />
          <Edge
            d="M410,310 L410,450 L175,450 L175,488"
            kind="dotted"
            label="model calls (OpenAI-compatible)"
            lx={292}
            ly={442}
          />
          <Edge d="M310,536 L368,536" kind="solid" label="routes" lx={339} ly={528} />
          <Edge d="M640,536 L698,536" kind="solid" label="calls" lx={669} ly={528} />

          {/* Legend */}
          <g className={styles.legend}>
            <path d="M40,618 L80,618" className={styles.solid} />
            <text x={88} y={622}>works today</text>
            <path d="M210,618 L250,618" className={styles.dashed} />
            <text x={258} y={622}>designed, contract in an ADR, not built yet</text>
            <path d="M560,618 L600,618" className={styles.dotted} />
            <text x={608} y={622}>composable over standard APIs, not wired yet</text>
          </g>
        </svg>
      </div>
    </figure>
  );
}
