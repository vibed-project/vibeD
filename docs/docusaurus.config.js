// @ts-check
import fs from 'node:fs';
import path from 'node:path';

// The projects of the stack. vibeD's own docs live in docs/; the others are
// vendored from their repositories into projects/<id>/ by
// scripts/sync-stack-docs.sh. Each gets its own docs instance, navbar tab and
// "Edit this page" link back to the repository that owns the page.
const GH = 'https://github.com/vibed-project';

// Landing page of a vendored project: its docs root when a page has
// `slug: /` (every project's intro does), otherwise its first top-level page
// in file-name order. The fallback covers a project whose intro page has not
// been vendored yet.
// Docusaurus loads this file as CommonJS, where __dirname is defined.
const SITE_DIR = typeof __dirname === 'string' ? __dirname : process.cwd();
function homeOf(id) {
  const dir = path.join(SITE_DIR, 'projects', id);
  const pages = fs.readdirSync(dir).filter((f) => /\.mdx?$/.test(f)).sort();
  const fm = (f) => (fs.readFileSync(path.join(dir, f), 'utf8').match(/^---\n([\s\S]*?)\n---/) || [])[1] || '';
  if (pages.some((f) => /^slug:\s*['"]?\/['"]?\s*$/m.test(fm(f)))) return `/${id}/`;
  return pages.length ? `/${id}/${pages[0].replace(/\.mdx?$/, '')}` : `/${id}/`;
}

/** @type {{id: string, label: string, repo: string, edit: (docPath: string) => string}[]} */
const siblings = [
  {
    id: 'hived',
    label: 'hiveD',
    repo: 'hiveD',
    // ADRs come from docs/adr/, everything else from website/docs/.
    edit: (p) => (p.startsWith('adr/') ? `docs/${p}` : `website/docs/${p}`),
  },
  {id: 'mindd', label: 'mindD', repo: 'mindD', edit: (p) => `website/docs/${p}`},
  {id: 'routed', label: 'routeD', repo: 'routeD', edit: (p) => `docs/${p}`},
  {id: 'steward', label: 'StewarD', repo: 'StewarD', edit: (p) => `docs/${p}`},
];

/** @type {import('@docusaurus/types').Config} */
const config = {
  title: 'vibeD',
  tagline: 'An open, self-hosted stack for running AI agents and the apps they build',
  url: 'https://vibed.run',
  baseUrl: '/',
  organizationName: 'vibed-project',
  projectName: 'vibed-project.github.io',
  favicon: 'img/vibed.ico',
  onBrokenLinks: 'throw',

  // Read by src/pages/index.js for the project cards.
  customFields: {
    stackHome: Object.fromEntries(siblings.map((s) => [s.id, homeOf(s.id)])),
  },

  presets: [
    [
      'classic',
      /** @type {import('@docusaurus/preset-classic').Options} */
      ({
        docs: {
          sidebarPath: './sidebars/vibed.js',
          editUrl: `${GH}/vibeD/tree/main/docs/`,
        },
        blog: {
          showReadingTime: true,
          editUrl: `${GH}/vibeD/tree/main/docs/`,
          blogTitle: 'Blog & Release Notes',
          blogDescription: 'vibeD project updates, release notes, and technical deep-dives.',
          blogSidebarTitle: 'Recent posts',
          blogSidebarCount: 'ALL',
        },
        theme: {
          customCss: './src/css/custom.css',
        },
      }),
    ],
  ],

  plugins: siblings.map((s) => [
    '@docusaurus/plugin-content-docs',
    /** @type {import('@docusaurus/plugin-content-docs').Options} */
    ({
      id: s.id,
      path: `projects/${s.id}`,
      routeBasePath: s.id,
      sidebarPath: `./sidebars/${s.id}.js`,
      editUrl: ({docPath}) => `${GH}/${s.repo}/edit/main/${s.edit(docPath)}`,
    }),
  ]),

  themeConfig:
    /** @type {import('@docusaurus/preset-classic').ThemeConfig} */
    ({
      navbar: {
        title: 'vibeD',
        logo: {
          alt: 'vibeD Logo',
          src: 'img/vibed-logo.webp',
        },
        items: [
          {
            type: 'dropdown',
            label: 'vibeD',
            position: 'left',
            items: [
              {type: 'docSidebar', sidebarId: 'docs', label: 'Docs'},
              {type: 'docSidebar', sidebarId: 'howtos', label: 'How-Tos'},
            ],
          },
          ...siblings.map((s) => ({
            type: 'docSidebar',
            sidebarId: 'main',
            docsPluginId: s.id,
            position: /** @type {const} */ ('left'),
            label: s.label,
          })),
          {
            to: '/blog',
            label: 'Blog',
            position: 'left',
          },
          {
            // Current release, shown left of the GitHub link. Bump on release.
            href: 'https://github.com/vibed-project/vibeD/releases',
            label: 'v0.7.0',
            position: 'right',
          },
          {
            type: 'dropdown',
            label: 'GitHub',
            position: 'right',
            items: [
              {label: 'vibeD', href: `${GH}/vibeD`},
              ...siblings.map((s) => ({label: s.label, href: `${GH}/${s.repo}`})),
            ],
          },
        ],
      },
      footer: {
        style: 'dark',
        links: [
          {
            title: 'vibeD',
            items: [
              {label: 'Overview', to: '/docs/'},
              {label: 'Installation', to: '/docs/getting-started/installation'},
              {label: 'First deployment', to: '/docs/getting-started/first-deployment'},
              {label: 'HTTP API', to: '/docs/reference/http-api'},
            ],
          },
          {
            title: 'The stack',
            items: [
              {label: 'How it fits together', to: '/#stack'},
              {label: 'hiveD (agent control plane)', to: '/hived/'},
              {label: 'mindD (agent memory)', to: '/mindd/'},
              {label: 'routeD (model routing)', to: '/routed/'},
              {label: 'StewarD (profile and consent)', to: homeOf('steward')},
            ],
          },
          {
            title: 'More',
            items: [
              {label: 'Blog', to: '/blog'},
              {label: 'vibeD releases', href: `${GH}/vibeD/releases`},
              {label: 'GitHub organization', href: GH},
            ],
          },
        ],
        copyright: `Copyright ${new Date().getFullYear()} the vibeD project. Built with Docusaurus.`,
      },
      prism: {
        additionalLanguages: ['bash', 'yaml', 'go', 'rust', 'protobuf', 'toml', 'json'],
      },
    }),
};

export default config;
