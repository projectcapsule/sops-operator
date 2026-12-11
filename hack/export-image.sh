#!/usr/bin/env bash
set -euo pipefail

: "${COMPONENT:?}" "${EXPORT_DIR:?}" "${KO_DOCKER_REPO:?}" "${KO_TAGS:?}" "${PLATFORMS:?}" "${RELEASE_TOOLS_DIR:?}"
export PATH="$RELEASE_TOOLS_DIR:$PATH"
if [[ -e "$EXPORT_DIR/image" || -e "$EXPORT_DIR/sbom" ]]; then
  echo 'Use a fresh EXPORT_DIR for each image export.' >&2
  exit 1
fi
mkdir -p "$EXPORT_DIR/sbom" .task
# ko includes the layout path in its returned reference, so keep it lowercase.
staging=".task/ko-export-$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
mkdir "$staging"
registry_pid=''
builder=''
cleanup() {
  if [[ -n "$registry_pid" ]]; then
    kill "$registry_pid" 2>/dev/null || true
    wait "$registry_pid" 2>/dev/null || true
  fi
  if [[ -n "$builder" ]]; then docker buildx rm "$builder" >/dev/null 2>&1 || true; fi
  rm -rf -- "$staging"
}
trap cleanup EXIT

if [[ "$COMPONENT" == controller ]]; then
  # The GnuPG base stays inside this build; it is never pushed to GHCR.
  mkdir "$staging/registry"
  crane registry serve --address 127.0.0.1:0 --disk "$staging/registry" > "$staging/registry.log" 2>&1 &
  registry_pid=$!
  port=''
  for ((attempt = 0; attempt < 50; attempt++)); do
    port=$(sed -n 's/.*serving on port \([0-9][0-9]*\)$/\1/p' "$staging/registry.log")
    if [[ -n "$port" ]]; then break; fi
    kill -0 "$registry_pid"
    sleep 0.1
  done
  [[ "$port" =~ ^[0-9]+$ ]] || { cat "$staging/registry.log" >&2; exit 1; }

  # Docker Desktop supplies emulation on macOS; Linux runners need binfmt.
  if [[ "$(uname -s)" == Linux ]]; then
    docker run --rm --privileged tonistiigi/binfmt@sha256:1b804311fe87047a4c96d38b4b3ef6f62fca8cd125265917a9e3dc3c996c39e6 --install amd64,arm64
  fi
  builder="sops-export-${staging##*-}"
  docker buildx create --name "$builder" --driver docker-container
  docker buildx build --builder "$builder" --platform "$PLATFORMS" --provenance=false \
    --output "type=oci,dest=$staging/base.tar" --file Dockerfile.base .
  mkdir "$staging/base"
  tar -xf "$staging/base.tar" -C "$staging/base"
  KO_DEFAULTBASEIMAGE=$(crane push "$staging/base" "127.0.0.1:$port/sops-operator-base:build")
  export KO_DEFAULTBASEIMAGE
fi

ko build "./cmd/$COMPONENT/" --bare --tags="$KO_TAGS" --push=false \
  --platform="$PLATFORMS" --oci-layout-path="$staging/image" --sbom-dir="$EXPORT_DIR/sbom"
mv -- "$staging/image" "$EXPORT_DIR/image"
