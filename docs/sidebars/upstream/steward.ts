// Sidebar for StewarD's docs on vibed.run. The site vendors docs/ and this
// file with its scripts/sync-stack-docs.sh, so a new page in docs/ appears
// there only once it is listed here. Doc ids are paths in docs/ without
// the .md extension. docs/adr/ is published but deliberately not listed:
// reference/design-decisions links to it.
import type {SidebarsConfig} from '@docusaurus/plugin-content-docs';

const sidebars: SidebarsConfig = {
  main: [
    {
      type: 'category',
      label: 'Get started',
      collapsed: false,
      items: ['intro', 'install', 'quickstart'],
    },
    {
      type: 'category',
      label: 'Concepts',
      collapsed: false,
      items: [
        'concepts/entries',
        'concepts/access',
        'concepts/suggestions-and-checks',
        'concepts/ledger',
        'concepts/local-and-shared-mode',
      ],
    },
    {
      type: 'category',
      label: 'How-to guides',
      collapsed: false,
      items: [
        'guides/connect-clients',
        'guides/manage-access',
        'guides/typed-entries',
        'guides/review-suggestions',
        'guides/approval-rules',
        'guides/verify-ledger',
        'guides/export-your-data',
        'guides/shared-mode',
        'guides/move-to-shared',
        'guides/deploy-kubernetes',
        'guides/encryption-at-rest',
        'guides/policy-decision-point',
        'guides/hived-agents',
      ],
    },
    {
      type: 'category',
      label: 'Reference',
      items: [
        'reference/cli',
        'reference/mcp',
        'reference/http-api',
        'reference/configuration',
        'reference/glossary',
        'reference/design-decisions',
      ],
    },
    {
      type: 'category',
      label: 'Operations and security',
      items: ['operations/security', 'operations/data'],
    },
  ],
};

export default sidebars;
