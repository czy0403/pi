#!/usr/bin/env bash
# Internal, device-bound pilot package builder. No registry push or public release.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?pass a pilot version}
instance=${2:-$version}
pilot='^0\.1\.0-p0\.[1-9][0-9]*(\.[1-9][0-9]*)?$'
[[ $version =~ $pilot && $instance =~ $pilot ]]
[[ $OWNER_DIGEST =~ ^[a-f0-9]{64}$ && $LAN_IP =~ ^[0-9.]+$ && $ROAM_DNS =~ ^[a-z0-9][a-z0-9-]{0,56}-roam\.local$ ]]
if [[ -z "${REMOTE_DEVICE_ID:-}" && -r /etc/vos/device-id ]]; then
  REMOTE_DEVICE_ID=$(tr -d '[:space:]' </etc/vos/device-id | tr '[:upper:]' '[:lower:]')
fi
REMOTE_DEVICE_ID=${REMOTE_DEVICE_ID:-}
REMOTE_DOMAINS=${REMOTE_DOMAINS:-d.ictrek.com,d.vivibit.com,d.cd220.ictrek.internal}
[[ $REMOTE_DEVICE_ID =~ ^[a-z0-9][a-z0-9-]{0,63}$ ]]
roam_prefix=${ROAM_DNS%-roam.local}
project=vr-${OWNER_DIGEST:0:24}
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
mkdir -p "$out/files/projects/vi-roam-instance"
printf 'GATEWAY_ARM_CPU_IMAGE=vi-roam-gateway:%s\nINSTANCE_ARM_CPU_IMAGE=vi-roam:%s\n' "$version" "$instance" >"$out/files/.env"
for file in src/*.{yml,md} src/projects/*/docker-compose.yml; do
  sed -e "s/__APP_VERSION__/$version/g" -e "s/__VOS_HOST__/$LAN_IP:1180/g" \
    -e "s/__ROAM_HOST__/$ROAM_DNS:1180/g" -e "s/__OWNER__/$OWNER_DIGEST/g" \
    -e "s/__PROJECT__/$project/g" -e "s/__ROAM_DNS__/$ROAM_DNS/g" \
    -e "s/__ROAM_PREFIX__/$roam_prefix/g" -e "s/__LAN_IP__/$LAN_IP/g" \
    -e "s/__REMOTE_DEVICE_ID__/$REMOTE_DEVICE_ID/g" \
    -e "s/__REMOTE_DOMAINS__/$REMOTE_DOMAINS/g" \
    -e "s/\${GATEWAY_ARM_CPU_IMAGE}/vi-roam-gateway:$version/g" \
    -e "s/\${INSTANCE_ARM_CPU_IMAGE}/vi-roam:$instance/g" "$file" > "$out/files/${file#src/}"
done
# Ensure no unresolved build placeholders remain.
if grep -rn '__APP_VERSION__\|__VOS_HOST__\|__ROAM_HOST__\|__OWNER__\|__PROJECT__\|__ROAM_DNS__\|__ROAM_PREFIX__\|__LAN_IP__\|__REMOTE_DEVICE_ID__\|__REMOTE_DOMAINS__' "$out/files"; then
  echo "unresolved placeholders found" >&2
  exit 1
fi
for image in "vi-roam-gateway:$version" "vi-roam:$instance"; do
  test "$(docker image inspect -f '{{.Architecture}}' "$image")" = arm64
done
gw_verify_args=(image "vi-roam-gateway:$version" --arch arm64 --compose "$out/files/docker-compose.yml")
if [[ "${GATEWAY_VERIFY_SKIP_EXEC:-0}" = 1 ]]; then
  gw_verify_args+=(--skip-exec)
fi
python3 p0/gateway/verify-gateway.py "${gw_verify_args[@]}"
export VOS_PROJECT_COMPOSE_NAME=$project VOS_HOST_GW_IP=172.20.0.1 VOS_APP_STORAGE_PATH=/tmp/vi-roam-check VOS_PROJECT_DATA_PATH=/tmp/vi-roam-check/projects/$project
docker compose -p vi-roam-check -f "$out/files/docker-compose.yml" --profile arm-cpu config -q
docker compose -p "$project" -f "$out/files/projects/vi-roam-instance/docker-compose.yml" config -q
python3 - "$out/files" "$ROAM_DNS" "$roam_prefix" "$REMOTE_DEVICE_ID" <<'PY'
import pathlib, sys, yaml
root, dns, prefix, dev_id = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3], sys.argv[4]
services = yaml.safe_load((root / "docker-compose.yml").read_text())["services"]
gateway = services["gateway"]
egress = services["egress"]
discovery = services["discovery"]
provisioner = services["provisioner"]
assert egress["image"] == gateway["image"] and egress["entrypoint"] == ["/egress"]
assert not egress.get("ports") and egress["cap_drop"] == ["ALL"] and egress["read_only"]
assert provisioner["image"] == gateway["image"] and provisioner["entrypoint"] == ["/provisioner"]
assert not provisioner.get("ports") and provisioner["cap_drop"] == ["ALL"] and provisioner["read_only"]
assert discovery["image"] == gateway["image"] and discovery["entrypoint"] == ["/mdns"]
assert discovery["environment"]["ROAM_DNS"] == dns
instance = yaml.safe_load((root / "projects/vi-roam-instance/docker-compose.yml").read_text())["services"]["roam"]
assert not gateway.get("ports") and not instance.get("ports")
assert instance["network_mode"] == "none"
assert gateway["environment"]["ROAM_HOST"] == dns + ":1180"
assert gateway["environment"]["REMOTE_DEVICE_ID"] == dev_id
assert f"traefik.tcp.routers.vi-roam-work.rule=HostSNIRegexp(`^{prefix}(-[a-f0-9]{{8}})?-(roam|preview)\\.local$$`)" in gateway["labels"]
assert f"traefik.http.routers.vi-roam-remote-work.rule=HostRegexp(`^{dev_id}--(r|p)-[a-f0-9]{{8}}\\.d\\..+$$`)" in gateway["labels"]
assert "traefik.http.routers.vi-roam.entrypoints=web" in gateway["labels"]
assert "traefik.http.routers.vi-roam-remote-portal.entrypoints=web-internal" in gateway["labels"]
assert "traefik.http.services.vi-roam-remote-portal.loadbalancer.server.port=8082" in gateway["labels"]
PY
tar -C "$out/files" -czf "$out/app.tar.gz" .env manifest.yml configs.yml routers.yml docker-compose.yml README.en.md README.zh-CN.md README.zh-TW.md projects
python3 scripts/check_offline.py "$out/app.tar.gz"
archive=vi-roam_${version}_pull.tar
tar -C "$out" -cf "$archive" app.tar.gz
test "$(tar tf "$archive")" = app.tar.gz
tar xfO "$archive" app.tar.gz | tar tzf -
sha256sum "$archive"
