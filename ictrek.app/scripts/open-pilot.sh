#!/usr/bin/env bash
# Device-specific Mac launcher for the P0-D acceptance run. No system trust or DNS changes.
set -euo pipefail
config=$(ssh -G tc35 2>/dev/null)
lan=$(awk '$1=="hostname" {print $2}' <<<"$config")
[[ $lan =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || { echo 'Configure tc35 with its VOS LAN IPv4 address and SSH user.' >&2; exit 1; }
pins=$(ssh -o BatchMode=yes -o StrictHostKeyChecking=yes tc35 "bash -se -- $lan" <<'REMOTE'
set -o pipefail
lan=$1
ip -o -4 addr show | awk '{split($4,a,"/");print a[1]}' | grep -Fx "$lan" >/dev/null
{
  openssl s_client -connect "127.0.0.1:1180" -servername "$lan" </dev/null 2>/dev/null |
    openssl x509 -pubkey -noout | openssl pkey -pubin -outform DER |
    openssl dgst -sha256 -binary | openssl base64 -A
  echo
  openssl s_client -showcerts -connect "$lan:1180" -servername m112-roam.local </dev/null 2>/dev/null |
    awk '/BEGIN CERTIFICATE/{buf=""; in_cert=1} in_cert{buf=buf $0 "\n"} /END CERTIFICATE/{last=buf; in_cert=0} END{printf "%s", last}' |
    openssl x509 -pubkey -noout | openssl pkey -pubin -outform DER |
    openssl dgst -sha256 -binary | openssl base64 -A
  echo
} | paste -sd, -
REMOTE
)
[[ $pins =~ ^[a-zA-Z0-9+/]{43}=,[a-zA-Z0-9+/]{43}=$ ]]
[[ ${pins%,*} != ${pins#*,} ]] || { echo 'Workspace TLS route is not ready.' >&2; exit 1; }
if [[ ${1:-} == --pins ]]; then printf '%s\n' "$pins"; exit; fi
profile=$(mktemp -d "${TMPDIR:-/tmp}/vi-roam.XXXXXXXX")
trap 'rm -rf "$profile"' EXIT
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --user-data-dir="$profile" --no-first-run --no-default-browser-check \
  --ignore-certificate-errors-spki-list="$pins" \
  "https://$lan:1180/#/app/app-drawer/com.ictrek.vi-roam/workspace"
