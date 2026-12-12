#!/usr/bin/env bash
# Build an image with podman and load it into the stack's kind cluster.
# Called by Tilt's custom_build: kind-build.sh <ref> <dockerfile> <context>
#
# Tilt passes $EXPECTED_REF as <ref> (a unique tilt-<hash> tag), so every
# rebuild gets a new tag and pods roll without an image pull: the image is
# already on the kind node.
set -euo pipefail

ref="$1" dockerfile="$2" context="$3"
cluster="${KIND_CLUSTER:-vibed-stack}"
export KIND_EXPERIMENTAL_PROVIDER="${KIND_EXPERIMENTAL_PROVIDER:-podman}"

podman build -t "$ref" -f "$dockerfile" "$context"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
podman save "$ref" -o "$tmp/image.tar"
kind load image-archive "$tmp/image.tar" --name "$cluster"
