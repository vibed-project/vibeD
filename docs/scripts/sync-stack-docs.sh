#!/usr/bin/env bash
# Vendor the hiveD, mindD, routeD and StewarD documentation into this site.
#
# Each sibling project keeps its docs in its own repository. That copy is the
# source of truth: fix a page there, then re-run this script here. Never edit
# anything under projects/ or sidebars/upstream/ by hand, the next sync
# overwrites it. Every vendored page's "Edit this page" link already points
# back at the source repository.
#
# Usage:
#   scripts/sync-stack-docs.sh                 # each repo at origin/main
#   HIVED_REF=v0.2.0 scripts/sync-stack-docs.sh  # also MINDD_REF, ROUTED_REF, STEWARD_REF
#   STACK_SRC=~/src scripts/sync-stack-docs.sh # where the sibling clones live
#
# STACK_SRC defaults to the directory that holds this vibeD checkout, which is
# where the sibling clones normally sit (vibeD-project/{vibeD,hiveD,...}). A
# sibling that isn't cloned there is shallow-cloned from GitHub into a temp
# directory instead, so the script also works in CI.
#
# The resolved commit of every project is written to projects/sources.json.
set -euo pipefail

SITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO_ROOT="$(git -C "$SITE_DIR" rev-parse --show-toplevel)"
STACK_SRC="${STACK_SRC:-$(dirname "$REPO_ROOT")}"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# name | GitHub repo | ref | docs dir in repo | sidebars file in repo | logo in repo
# The sidebars file and the logo are optional. Without a sidebars file the
# site's sidebars/<name>.js generates the sidebar from the docs' front matter
# (sidebar_position, _category_.json), so new upstream pages show up on the
# next sync without a change here.
PROJECTS=(
  "hived|hiveD|${HIVED_REF:-origin/main}|website/docs|website/sidebars.ts|website/static/img/hived-logo.png"
  "mindd|mindD|${MINDD_REF:-origin/main}|website/docs|website/sidebars.ts|website/static/img/mindd-logo.png"
  "routed|routeD|${ROUTED_REF:-origin/main}|docs|website/sidebars.ts|website/static/img/routed-logo.png"
  "steward|StewarD|${STEWARD_REF:-origin/main}|docs|website/sidebars.ts|docs/img/steward.png"
)
# Extra directories copied into a project's docs: name | dir in repo | target subdir.
# hiveD serves its ADRs from docs/adr/ as a second docs instance; here they are
# a category inside the hiveD docs instead.
EXTRAS=(
  "hived|docs/adr|adr"
)

resolve_repo() { # name, GitHub repo -> path of a git repo holding it
  local gh="$2" local_clone="$STACK_SRC/$2"
  if git -C "$local_clone" rev-parse --git-dir >/dev/null 2>&1; then
    git -C "$local_clone" fetch --quiet origin 2>/dev/null || echo "warn: could not fetch $gh, using local refs" >&2
    echo "$local_clone"
  else
    git clone --quiet --filter=blob:none --no-checkout "https://github.com/vibed-project/$gh.git" "$TMP/$gh"
    echo "$TMP/$gh"
  fi
}

extract() { # repo, ref, path in repo, destination dir
  mkdir -p "$4"
  local strip
  strip="$(awk -F/ '{print NF}' <<<"$3")"
  git -C "$1" archive "$2" "$3" | tar -x -C "$4" --strip-components="$strip"
}

# A relative Markdown link that leaves the vendored docs dir (for example
# ../spec/ledger.md) has no page on this site and would fail the build's
# broken-link check. Point it at the file in the source repository instead,
# at the vendored commit.
link_out() { # destination dir, docs dir in repo, GitHub repo, commit
  find "$1" -name '*.md' -o -name '*.mdx' | while read -r f; do
    DEST="$1" SRC="$2" GH="$3" COMMIT="$4" perl -i -pe '
      BEGIN { use File::Spec; }
      s{\]\((?!https?:|mailto:|#|/)([^)\s]+)\)}{
        my ($t, $frag) = ($1 =~ /^([^#]*)(#.*)?$/); $frag //= "";
        my $rel = File::Spec->abs2rel($ARGV, $ENV{DEST});        # file in docs dir
        my @dir = split m{/}, $rel; pop @dir;                    # its directory
        my @p = (split(m{/}, $ENV{SRC}), @dir);
        my $out = 0;
        for my $seg (split m{/}, $t) {
          if ($seg eq "..") { $out = 1 if @p <= scalar(split m{/}, $ENV{SRC}); pop @p }
          elsif ($seg ne "." && $seg ne "") { push @p, $seg }
        }
        $out ? "](https://github.com/vibed-project/$ENV{GH}/blob/$ENV{COMMIT}/" . join("/", @p) . "$frag)" : "]($t$frag)"
      }ge' "$f"
  done
}

json="{"
for entry in "${PROJECTS[@]}"; do
  IFS='|' read -r name gh ref docs sidebars logo <<<"$entry"
  repo="$(resolve_repo "$name" "$gh")"
  commit="$(git -C "$repo" rev-parse --verify "$ref^{commit}")"
  short="${commit:0:7}"
  echo "$gh: $ref -> $short"

  dest="$SITE_DIR/projects/$name"
  rm -rf "$dest"
  extract "$repo" "$commit" "$docs" "$dest"
  for extra in "${EXTRAS[@]}"; do
    IFS='|' read -r ename edir etarget <<<"$extra"
    [[ "$ename" == "$name" ]] || continue
    rm -rf "${dest:?}/$etarget"
    extract "$repo" "$commit" "$edir" "$dest/$etarget"
  done

  link_out "$dest" "$docs" "$gh" "$commit"

  mkdir -p "$SITE_DIR/sidebars/upstream" "$SITE_DIR/static/img/stack"
  if [[ -n "$sidebars" ]]; then
    git -C "$repo" show "$commit:$sidebars" >"$SITE_DIR/sidebars/upstream/$name.ts"
  fi
  if [[ -n "$logo" ]]; then
    git -C "$repo" show "$commit:$logo" >"$SITE_DIR/static/img/stack/$name-logo.png"
  fi

  json+="$( [[ "$json" == "{" ]] || echo ",")
  \"$name\": {\"repo\": \"vibed-project/$gh\", \"ref\": \"$ref\", \"commit\": \"$commit\"}"
done
json+=$'\n}\n'
printf '%s' "$json" >"$SITE_DIR/projects/sources.json"
echo "wrote projects/sources.json"
