import type {SidebarsConfig} from '@docusaurus/plugin-content-docs';

const sidebars: SidebarsConfig = {
  main: [
    'intro',
    'install',
    'quickstart',
    'security',
    'guides/use-cases',
    'guides/framework-adapters',
    {
      type: 'category',
      label: 'Concepts',
      collapsed: false,
      items: [
        'concepts/architecture',
        'concepts/capabilities',
        'concepts/namespaces',
        'concepts/lineage',
        'concepts/policy',
        'concepts/tenant-isolation',
        'concepts/encryption-at-rest',
      ],
    },
    {
      type: 'category',
      label: 'Building blocks',
      collapsed: false,
      items: [
        'blocks/kv',
        'blocks/episodic',
        'blocks/semantic',
        'blocks/artifact',
        'blocks/lease',
        'blocks/graph',
        'blocks/admin',
      ],
    },
    {
      type: 'category',
      label: 'Configuration',
      items: [
        'config/reference',
        'config/hot-reload',
      ],
    },
    {
      type: 'category',
      label: 'Operations',
      items: [
        'ops/tls',
        'ops/key-rotation',
        'ops/observability',
        'ops/ingest',
        'ops/context',
      ],
    },
    {
      type: 'category',
      label: 'Clients',
      items: [
        'clients/python',
        'clients/typescript',
        'clients/go',
        'clients/http-gateway',
        'clients/grpc',
        'clients/mcp',
      ],
    },
    {
      type: 'category',
      label: 'Deployment',
      items: [
        'deploy/docker',
        'deploy/helm',
      ],
    },
  ],
};

export default sidebars;
