#!/usr/bin/env bash
# Generate release-side evidence from a finished instance image without running any project scripts.
set -euo pipefail
image=${1:?instance image}
target=${2:?new output directory}
id=$(docker image inspect -f '{{.Id}}' "$image")
arch=$(docker image inspect -f '{{.Architecture}}' "$image")
mkdir "$target"
docker run --rm --network none "$id" cat /opt/vi-tools/tools.lock.json > "$target/tools.lock.json"
docker run --rm --network none "$id" tools docs > "$target/tools.md"
docker run --rm --network none "$id" tools verify > "$target/verify.txt"
SYFT_CHECK_FOR_APP_UPDATE=false syft scan "docker:$id" -q -o "cyclonedx-json=$target/sbom.cdx.json"
python3 - "$target" "$arch" "$id" <<'PY'
import json, sys, pathlib
dest, arch, image = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3]
lock = json.loads((dest / 'tools.lock.json').read_text())
sbom = json.loads((dest / 'sbom.cdx.json').read_text())
assert lock['arch'] == arch and sbom['bomFormat'] == 'CycloneDX'
components = {(x['name'], x.get('version')) for x in sbom['components']}
missing = [t['name'] for t in lock['tools'] if (t['package'], t['packageVersion']) not in components]
assert not set(missing).intersection({'gh','git','curl'})
report = dict(architecture=arch, image_id=image, toolCount=len(lock['tools']), components=len(components), unmatched=missing)
(dest / 'inventory.json').write_text(json.dumps(report, indent=2)+'\n')
print(report)
PY
(cd "$target" && sha256sum inventory.json tools.lock.json tools.md verify.txt sbom.cdx.json > SHA256SUMS)
