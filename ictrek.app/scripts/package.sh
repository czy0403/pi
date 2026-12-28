#!/usr/bin/env bash
# Internal, device-bound P0-B only. No registry push or public release.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?pass a pilot version}
instance=${2:-$version}
[[ $version =~ ^0\.1\.0-p0\.[1-9][0-9]*$ && $instance =~ ^0\.1\.0-p0\.[1-9][0-9]*$ ]]
[[ $OWNER_DIGEST =~ ^[a-f0-9]{64}$ && $LAN_IP =~ ^[0-9.]+$ && $ROAM_DNS =~ ^[a-z0-9-]+\.test$ ]]
project=vr-${OWNER_DIGEST:0:24}
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
mkdir -p "$out/files/projects/vi-roam-instance"
printf 'GATEWAY_ARM_CPU_IMAGE=vi-roam-gateway:%s\nINSTANCE_ARM_CPU_IMAGE=vi-roam:%s\n' "$version" "$instance" >"$out/files/.env"
for file in src/*.{yml,md} src/projects/*/docker-compose.yml; do
  sed -e "s/__APP_VERSION__/$version/g" -e "s/__VOS_HOST__/$LAN_IP:1180/g" \
    -e "s/__ROAM_HOST__/$ROAM_DNS:43129/g" -e "s/__OWNER__/$OWNER_DIGEST/g" \
    -e "s/__PROJECT__/$project/g" -e "s/__LAN_IP__/$LAN_IP/g" \
    -e "s/\${GATEWAY_ARM_CPU_IMAGE}/vi-roam-gateway:$version/g" \
    -e "s/\${INSTANCE_ARM_CPU_IMAGE}/vi-roam:$instance/g" "$file" > "$out/files/${file#src/}"
done
for image in "vi-roam-gateway:$version" "vi-roam:$instance"; do
  test "$(docker image inspect -f '{{.Architecture}}' "$image")" = arm64
done
export VOS_PROJECT_COMPOSE_NAME=$project VOS_HOST_GW_IP=172.20.0.1
docker compose -p vi-roam-check -f "$out/files/docker-compose.yml" --profile arm-cpu config -q
docker compose -p "$project" -f "$out/files/projects/vi-roam-instance/docker-compose.yml" config -q
tar -C "$out/files" -czf "$out/app.tar.gz" .env manifest.yml configs.yml routers.yml docker-compose.yml README.en.md README.zh-CN.md README.zh-TW.md projects
archive=vi-roam_${version}_pull.tar
tar -C "$out" -cf "$archive" app.tar.gz
test "$(tar tf "$archive")" = app.tar.gz
tar xfO "$archive" app.tar.gz | tar tzf -
sha256sum "$archive"
