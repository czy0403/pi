#!/usr/bin/env bash
# On the device, after VOS reports the project deployed, install via the running Pi's CLI.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $OWNER_DIGEST =~ ^[a-f0-9]{64}$ && $LAN_IP =~ ^[0-9.]+$ ]]
container="vr-${OWNER_DIGEST:0:24}-roam-1"
test "$(docker inspect -f '{{.Config.User}}' "$container")" = node
test "$(docker inspect -f '{{.HostConfig.NetworkMode}}' "$container")" = none
[[ $(docker inspect -f '{{.Config.Image}}' "$container") =~ ^vi-roam:0\.1\.0-p0\.(1|5)$ ]]
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cp plugins/vos-frame/{*.json,plugin.ts,README.md} "$dir/"
sed "s/__VOS_HOST__/$LAN_IP:1180/g" plugins/vos-frame/server.ts >"$dir/server.ts"
dest=/home/node/.local/vi-roam/frame-0.1.0-checked
docker exec "$container" sh -ec 'mkdir -p /home/node/.local/vi-roam && mkdir "$1"' sh "$dest"
tar -C "$dir" -cf - package.json plugin.json server.ts plugin.ts README.md tsconfig.json | docker exec -i "$container" tar -C "$dest" -xf -
pi=(docker exec "$container" node --conditions=source --disable-warning=ExperimentalWarning /opt/pi/apps/roam/src/bin.ts)
"${pi[@]}" plugin check "$dest"
"${pi[@]}" plugin install "$dest" --yes
