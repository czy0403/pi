#!/bin/sh
# Feed this to sh in a disposable, network-disabled instance with an empty /bridge.
set -eu
test "$(id -un)" = node
test -w /home/node/work
for path in apps packages scripts node_modules/typescript node_modules/@biomejs/biome; do
    test ! -e "/opt/pi/$path" || { echo "Unexpected development files: $path" >&2; exit 1; }
done
tools verify
du -sb /opt/pi
cli=/opt/pi/node_modules/.bin/pi-roam
"$cli" --version
export ROAM_HOST=test-roam.local:1180 PLATFORM_HOST=test.local:1180 PI_ROAM_LOCAL_PI_ENV=1
node /opt/pi/bridge.mjs &
pid=$!
trap 'kill "$pid" 2>/dev/null || true' EXIT
curl -fs --retry 60 --retry-delay 1 --retry-connrefused --retry-max-time 90 --max-time 10 \
    -o /dev/null http://127.0.0.1:43127/ || { echo "Roam did not become ready" >&2; exit 1; }
"$cli" status
"$cli" plugin list --json | jq -e '
    [.plugins[] | select(.state == "loaded") | .name] as $loaded |
    ["ictrek.environment", "ictrek.scheduler", "ictrek.vos-frame"] - $loaded == []
'
# The response contains a one-time owner link. Discard it without logging.
curl -fsS --max-time 20 --unix-socket /bridge/run/control -X POST -o /dev/null http://localhost/login
