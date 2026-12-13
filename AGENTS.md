# Agent instructions for vibeD

How to build, test, lint and submit changes is in
[CONTRIBUTING.md](CONTRIBUTING.md). Follow it, in particular:

- Conventional commit titles (`feat:`, `fix(scope):`, `docs:`, ...).
- Every commit is signed off under the [DCO](DCO): `git commit -s`.
- Generated code (CRDs, DeepCopy, OpenAPI stubs) is regenerated with the
  `make` targets, never edited by hand.
- User-visible changes get an entry under "Unreleased" in
  [CHANGELOG.md](CHANGELOG.md).

## Documentation

Every PR that adds or changes user-visible behaviour (a `feat`, or a `fix`
that changes how something is used, configured, deployed or what it outputs)
updates the website docs in `docs/docs/` in the same PR. If no docs change is
needed, say why in the PR description.

The website (vibed.run) is the Docusaurus site in `docs/`. New pages go into
`docs/sidebars/vibed.js`. `docs/projects/` and `docs/sidebars/upstream/` are
mirrored from the other projects by `docs/scripts/sync-stack-docs.sh`: fix
those pages in their own repository, never here.
