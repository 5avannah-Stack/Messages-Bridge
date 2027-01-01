#!/bin/sh
# Keeps every version of a server bridge public. A bridge's version is the newest heading in its CHANGES.md.
#   release.sh check     fails when a bridge changed without a new version, or a version has no line on what changed
#   release.sh publish   also builds and tests each version that has no tags yet, and pushes its two tags (README.md)
set -eu
mode=${1:-check}
cd "$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"

fail() { echo "$1" >&2; exit 1; }

for bridge in whatsapp instagram; do
  folder=server-bridges/$bridge
  version=$(sed -n 's/^## \(v[^ ]*\) ([0-9-]*)$/\1/p' "$folder/CHANGES.md" | head -1)
  release=$(sed -n 's/^ARG VERSION=//p' "$folder/Dockerfile")
  printf '%s\n' "$version" | grep -qx "$release-p[0-9][0-9]*" || fail "$bridge: CHANGES.md starts with '$version', but the Dockerfile builds $release"
  # The lines under the newest heading, up to the next one.
  notes=$(awk '/^## /{n++; next} n==1' "$folder/CHANGES.md" | sed '/^$/d')
  [ -n "$notes" ] || fail "$bridge: $version has no line on what changed"
  tag=$bridge-$version
  if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
    [ "$(git rev-parse "$tag:$folder")" = "$(git rev-parse "HEAD:$folder")" ] || fail "$bridge changed since $tag: give it a new version in CHANGES.md"
    echo "$tag is public"
    continue
  fi
  echo "$tag is new"
  [ "$mode" = publish ] || continue

  # The whole build, whose tests have to pass, and then the source it was made from.
  docker build -q -t "$tag" "$folder"
  docker build -q --target source -t "$tag-source" "$folder"
  work=$(mktemp -d)
  container=$(docker create "$tag-source")
  docker cp -q "$container:/build/." "$work/tree"
  docker rm "$container" >/dev/null
  # Upstream's history stays upstream. Its CI files aren't part of the source and a workflow may not push them.
  rm -rf "$work/tree/.git" "$work/tree/.github"
  cp "$folder/CHANGES.md" "$work/tree/CHANGES-OURS.md"
  GIT_INDEX_FILE=$work/index git --work-tree="$work/tree" add -A -f .
  tree=$(GIT_INDEX_FILE=$work/index git write-tree)
  commit=$(git commit-tree "$tree" -m "$bridge $version: upstream $release with our changes" -m "$notes")
  rm -rf "$work"
  git tag -a "$tag" -m "$bridge $version" -m "$notes"
  git tag -a "$tag-source" "$commit" -m "$bridge $version, the whole changed source" -m "$notes"
  git push --atomic origin "refs/tags/$tag" "refs/tags/$tag-source"
done
