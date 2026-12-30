#!/usr/bin/env bash
# Universal multi-arch VOS pull-mode package builder for Vi Roam.
# Resolves amd-cpu and arm-cpu images from PACKAGE_IMAGE_ENV_FILE, explicit env vars,
# or the canonical Feishu release spreadsheet, renders all templates without device-bound
# placeholders, runs offline/Compose/contract checks, and outputs vi-roam_<version>_pull.tar.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC_DIR="${ROOT_DIR}/src"
DIST_DIR="${ROOT_DIR}/dist"
VERSION_FILE="${ROOT_DIR}/VERSION"

SPREADSHEET_TOKEN="${FEISHU_SPREADSHEET_TOKEN:-Htotsn3oahO1zxt73YMcaB1zn8e}"
FEISHU_CONFIG_FILE="${FEISHU_CONFIG_FILE:-${HOME}/.feishu.components.json}"
FEISHU_FALLBACK_CONFIG_FILE="${FEISHU_FALLBACK_CONFIG_FILE:-${HOME}/.feishu.json}"
FEISHU_SHEET_AMD_CPU="${FEISHU_SHEET_AMD_CPU:-AMD_with_cuda}"
FEISHU_SHEET_ARM_CPU="${FEISHU_SHEET_ARM_CPU:-ARM_with_cuda}"

PACKAGE_VERSION="${PACKAGE_VERSION:-}"
IMAGE_ENV_FILE="${PACKAGE_IMAGE_ENV_FILE:-}"
OUT_ARCHIVE=""
VERIFY_LOCAL_GATEWAY=""

usage() {
  cat <<'EOF'
Usage:
  ./scripts/package.sh [--version <semver>] [--image-env <file>] [--out <archive.tar>]
                       [--verify-local-gateway amd64|arm64|both]

Image resolution order:
  1. --image-env <file> or PACKAGE_IMAGE_ENV_FILE=<file>
  2. Explicit env vars: GATEWAY_AMD_CPU_IMAGE, INSTANCE_AMD_CPU_IMAGE,
                        GATEWAY_ARM_CPU_IMAGE, INSTANCE_ARM_CPU_IMAGE
  3. Canonical Feishu release spreadsheet lookup (Htotsn3oahO1zxt73YMcaB1zn8e)
EOF
}

while (($# > 0)); do
  case "$1" in
    --version)
      (($# >= 2)) || { usage >&2; exit 2; }
      PACKAGE_VERSION="$2"
      shift 2
      ;;
    --image-env)
      (($# >= 2)) || { usage >&2; exit 2; }
      IMAGE_ENV_FILE="$2"
      shift 2
      ;;
    --out)
      (($# >= 2)) || { usage >&2; exit 2; }
      OUT_ARCHIVE="$2"
      shift 2
      ;;
    --verify-local-gateway)
      (($# >= 2)) || { usage >&2; exit 2; }
      VERIFY_LOCAL_GATEWAY="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "[ERROR] unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

select_python() {
  local cand
  if [[ -n "${PYTHON_BIN:-}" ]]; then
    "$PYTHON_BIN" -c "import yaml" >/dev/null 2>&1 || { echo "[ERROR] PYTHON_BIN lacks PyYAML: ${PYTHON_BIN}" >&2; exit 1; }
    return
  fi
  for cand in python3 python; do
    if command -v "$cand" >/dev/null 2>&1 && "$cand" -c "import yaml" >/dev/null 2>&1; then
      PYTHON_BIN="$cand"
      return
    fi
  done
  echo "[ERROR] Python 3 with PyYAML is required" >&2
  exit 1
}

select_python

if [[ -z "$PACKAGE_VERSION" ]]; then
  [[ -r "$VERSION_FILE" ]] || { echo "[ERROR] missing ${VERSION_FILE} and PACKAGE_VERSION not set" >&2; exit 1; }
  PACKAGE_VERSION="$(tr -d '[:space:]' < "$VERSION_FILE")"
fi

if [[ ! "$PACKAGE_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+([+-][0-9A-Za-z.-]+)?$ ]]; then
  echo "[ERROR] invalid SemVer PACKAGE_VERSION: ${PACKAGE_VERSION}" >&2
  exit 1
fi

out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT

mkdir -p "$out/files/projects/vi-roam-instance-amd" "$out/files/projects/vi-roam-instance-arm"
ENV_OUT="$out/files/.env"

# Step 1: Build .env first (from explicit map, env vars, or Feishu spreadsheet).
"$PYTHON_BIN" - "$ENV_OUT" "$IMAGE_ENV_FILE" "$SPREADSHEET_TOKEN" "$FEISHU_CONFIG_FILE" "$FEISHU_FALLBACK_CONFIG_FILE" "$FEISHU_SHEET_AMD_CPU" "$FEISHU_SHEET_ARM_CPU" <<'PYENV'
import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

env_out, image_env_file, spreadsheet_token, cfg_primary, cfg_fallback, sheet_amd, sheet_arm = sys.argv[1:8]
required_keys = (
    "GATEWAY_AMD_CPU_IMAGE",
    "INSTANCE_AMD_CPU_IMAGE",
    "GATEWAY_ARM_CPU_IMAGE",
    "INSTANCE_ARM_CPU_IMAGE",
)
image_re = re.compile(r"^[A-Za-z0-9._/@:+-]+$")

def validate_image(key: str, val: str) -> str:
    v = val.strip()
    if not v or not image_re.fullmatch(v):
        raise SystemExit(f"[ERROR] invalid image reference for {key}: {val!r}")
    tail = v.split("/")[-1]
    if "@sha256:" not in v and (":" not in tail or v.endswith(":latest")):
        raise SystemExit(f"[ERROR] {key} must pin an immutable version tag or digest: {v!r}")
    return v

def load_from_env_file(path: Path) -> dict[str, str]:
    if not path.is_file():
        raise SystemExit(f"[ERROR] PACKAGE_IMAGE_ENV_FILE not found: {path}")
    out: dict[str, str] = {}
    for lineno, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if "=" not in line:
            raise SystemExit(f"[ERROR] invalid line {lineno} in {path}")
        k, v = line.split("=", 1)
        k = k.strip()
        v = v.strip().strip('"').strip("'")
        if k in required_keys:
            out[k] = validate_image(k, v)
    return out

def load_feishu_creds() -> tuple[str, str]:
    app_id = os.environ.get("FEISHU_APP_ID", "").strip()
    app_secret = os.environ.get("FEISHU_APP_SECRET", "").strip()
    if app_id and app_secret:
        return app_id, app_secret
    for candidate in (cfg_primary, cfg_fallback):
        p = Path(candidate)
        if not p.is_file():
            continue
        data = json.loads(p.read_text(encoding="utf-8"))
        aid = str(data.get("feishu_app_id") or "").strip()
        sec = str(data.get("feishu_app_secret") or "").strip()
        if aid and sec:
            return aid, sec
    raise SystemExit(
        "[ERROR] missing Feishu credentials (expected FEISHU_APP_ID/FEISHU_APP_SECRET or "
        f"{cfg_primary} / {cfg_fallback} with feishu_app_id and feishu_app_secret)"
    )

def feishu_json(url: str, token: str | None = None, payload: dict | None = None) -> dict:
    headers = {"Content-Type": "application/json; charset=utf-8"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    body = json.dumps(payload).encode("utf-8") if payload is not None else None
    req = urllib.request.Request(url, data=body, headers=headers, method="POST" if body else "GET")
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except urllib.error.URLError as exc:
        raise SystemExit(f"[ERROR] Feishu request failed: {exc}") from exc

def resolve_from_feishu() -> dict[str, str]:
    app_id, app_secret = load_feishu_creds()
    tok_resp = feishu_json(
        "https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal",
        payload={"app_id": app_id, "app_secret": app_secret},
    )
    if tok_resp.get("code") != 0 or not tok_resp.get("tenant_access_token"):
        raise SystemExit(f"[ERROR] Feishu auth failed: code={tok_resp.get('code')}")
    token = tok_resp["tenant_access_token"]

    meta = feishu_json(
        f"https://open.feishu.cn/open-apis/sheets/v3/spreadsheets/{spreadsheet_token}/sheets/query",
        token=token,
    )
    if meta.get("code") != 0:
        raise SystemExit(f"[ERROR] Feishu sheets query failed: code={meta.get('code')}")
    sheets = {s["title"]: s["sheet_id"] for s in meta.get("data", {}).get("sheets", [])}

    def lookup_sheet(sheet_title: str, components: dict[str, str]) -> dict[str, str]:
        if sheet_title not in sheets:
            raise SystemExit(f"[ERROR] Feishu sheet not found: {sheet_title}")
        sheet_id = sheets[sheet_title]
        rng = urllib.parse.quote(f"{sheet_id}!A1:AZ200", safe="!")
        vals = feishu_json(
            f"https://open.feishu.cn/open-apis/sheets/v2/spreadsheets/{spreadsheet_token}/values/{rng}?valueRenderOption=ToString",
            token=token,
        )
        if vals.get("code") != 0:
            raise SystemExit(f"[ERROR] Feishu read {sheet_title} failed: code={vals.get('code')}")
        rows = vals.get("data", {}).get("valueRange", {}).get("values") or []
        if len(rows) < 3:
            raise SystemExit(f"[ERROR] Feishu sheet {sheet_title} has insufficient rows")
        header = [str(c).strip() if c is not None else "" for c in rows[0]]
        repos = [str(c).strip() if c is not None else "" for c in rows[1]]
        resolved: dict[str, str] = {}
        for env_key, comp_name in components.items():
            if comp_name not in header:
                raise SystemExit(f"[ERROR] component column {comp_name!r} missing in Feishu sheet {sheet_title}")
            col = header.index(comp_name)
            repo = repos[col] if col < len(repos) else ""
            if not repo:
                raise SystemExit(f"[ERROR] repository URI missing for {comp_name!r} in {sheet_title}")
            latest_tag = ""
            for row in rows[2:]:
                if col < len(row) and row[col] is not None and str(row[col]).strip():
                    latest_tag = str(row[col]).strip()
                    break
            if not latest_tag:
                raise SystemExit(f"[ERROR] no release tag found for {comp_name!r} in {sheet_title}")
            resolved[env_key] = validate_image(env_key, f"{repo}:{latest_tag}")
        return resolved

    out = {}
    out.update(lookup_sheet(sheet_amd, {
        "GATEWAY_AMD_CPU_IMAGE": "vi-roam-gateway",
        "INSTANCE_AMD_CPU_IMAGE": "vi-roam",
    }))
    out.update(lookup_sheet(sheet_arm, {
        "GATEWAY_ARM_CPU_IMAGE": "vi-roam-gateway",
        "INSTANCE_ARM_CPU_IMAGE": "vi-roam",
    }))
    return out

if image_env_file:
    images = load_from_env_file(Path(image_env_file))
elif all(os.environ.get(k, "").strip() for k in required_keys):
    images = {k: validate_image(k, os.environ[k]) for k in required_keys}
else:
    images = resolve_from_feishu()

missing = [k for k in required_keys if not images.get(k)]
if missing:
    raise SystemExit(f"[ERROR] missing required image keys: {', '.join(missing)}")

Path(env_out).write_text("".join(f"{k}={images[k]}\n" for k in required_keys), encoding="utf-8")
PYENV

# Step 2: Render all text templates and copy binary assets.
cp "${SRC_DIR}/icon.png" "$out/files/icon.png"

"$PYTHON_BIN" - "$SRC_DIR" "$out/files" "$ENV_OUT" "$PACKAGE_VERSION" <<'PYRENDER'
import re
import sys
from pathlib import Path

src_dir, dst_dir, env_path, version = Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3]), sys.argv[4]

images: dict[str, str] = {}
for line in env_path.read_text(encoding="utf-8").splitlines():
    if "=" in line:
        k, v = line.split("=", 1)
        images[k.strip()] = v.strip()

text_files = [
    "manifest.yml",
    "configs.yml",
    "routers.yml",
    "docker-compose.yml",
    "README.en.md",
    "README.zh-CN.md",
    "README.zh-TW.md",
    "projects/vi-roam-instance-amd/docker-compose.yml",
    "projects/vi-roam-instance-arm/docker-compose.yml",
]

forbidden_re = re.compile(
    r"__(?:APP_VERSION|VOS_HOST|ROAM_HOST|OWNER|PROJECT|ROAM_DNS|ROAM_PREFIX|LAN_IP|REMOTE_DEVICE_ID|REMOTE_DOMAINS)__"
    r"|\$\{(?:GATEWAY|INSTANCE)_(?:AMD|ARM)_CPU_IMAGE\}"
)

for rel in text_files:
    src = src_dir / rel
    if not src.is_file():
        raise SystemExit(f"[ERROR] missing source file: {src}")
    content = src.read_text(encoding="utf-8")
    content = content.replace("__APP_VERSION__", version)
    for k, v in images.items():
        content = content.replace(f"${{{k}}}", v)
    leftover = forbidden_re.findall(content)
    if leftover:
        raise SystemExit(f"[ERROR] unresolved placeholder(s) in {rel}: {', '.join(sorted(set(leftover)))}")
    target = dst_dir / rel
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(content, encoding="utf-8")
PYRENDER

# Step 3: Validate staged manifest, icon, Compose contracts, and Gateway entrypoints.
"$PYTHON_BIN" - "$out/files" "$ROOT_DIR/p0/gateway/verify-gateway.py" "$PACKAGE_VERSION" <<'PYVALIDATE'
import importlib.util
import sys
from pathlib import Path
import yaml

root = Path(sys.argv[1])
verify_path = Path(sys.argv[2])
expected_version = sys.argv[3]

# Validate PNG icon header.
icon_bytes = (root / "icon.png").read_bytes()
if len(icon_bytes) < 24 or icon_bytes[:8] != b"\x89PNG\r\n\x1a\n":
    raise SystemExit("[ERROR] icon.png is missing or not a valid PNG")

manifest = yaml.safe_load((root / "manifest.yml").read_text(encoding="utf-8"))
configs = yaml.safe_load((root / "configs.yml").read_text(encoding="utf-8"))
routers = yaml.safe_load((root / "routers.yml").read_text(encoding="utf-8"))
compose = yaml.safe_load((root / "docker-compose.yml").read_text(encoding="utf-8"))

assert manifest["id"] == "com.ictrek.vi-roam"
assert manifest["version"] == expected_version
assert manifest.get("icon") == "icon.png"
assert sorted(manifest.get("arch") or []) == ["amd64", "arm64"]
assert manifest.get("require-profiles") is True
assert manifest["oauth2"]["client"]["redirect_uris"] == ["https://app.vos-platform.internal/callback"]

profiles = {p["name"]: p for p in (manifest.get("profiles") or [])}
assert set(profiles.keys()) == {"amd-cpu", "arm-cpu"}, f"unexpected profiles: {list(profiles)}"
assert profiles["amd-cpu"]["caps"]["arch"] == "amd64"
assert profiles["arm-cpu"]["caps"]["arch"] == "arm64"
assert "arm-cpu" in (profiles["amd-cpu"].get("conflicts") or [])
assert "amd-cpu" in (profiles["arm-cpu"].get("conflicts") or [])

projects = {p["name"] for p in (manifest.get("projects") or [])}
assert projects == {"vi-roam-instance-amd", "vi-roam-instance-arm"}, f"unexpected projects: {projects}"

def check_localized(val, ctx: str) -> None:
    if isinstance(val, str):
        assert val.strip(), f"empty localized string in {ctx}"
    elif isinstance(val, dict):
        assert val, f"empty localized map in {ctx}"
        for k, v in val.items():
            assert isinstance(k, str) and isinstance(v, str) and v.strip(), (
                f"invalid LocalizedText entry in {ctx}: {k!r}={v!r}"
            )
    else:
        raise AssertionError(f"invalid LocalizedText in {ctx}: {val!r}")

check_localized(manifest.get("name"), "manifest.name")
check_localized(manifest.get("description"), "manifest.description")

allowed_config_types = {"string", "integer", "number", "boolean", "array", "path"}
for cfg in configs.get("configs") or []:
    assert cfg.get("type") in allowed_config_types, f"invalid config type: {cfg}"
    check_localized(cfg.get("title"), f"configs[{cfg.get('name')}].title")
    if "description" in cfg:
        check_localized(cfg.get("description"), f"configs[{cfg.get('name')}].description")

assert routers.get("router-type") == "structured"
assert any(r.get("entry-point") is True for r in (routers.get("routers") or []))
for r in routers.get("routers") or []:
    check_localized(r.get("title"), f"routers[{r.get('id')}].title")

services = compose["services"]
for suffix, profile_name, proj_name in (
    ("amd", "amd-cpu", "vi-roam-instance-amd"),
    ("arm", "arm-cpu", "vi-roam-instance-arm"),
):
    gw = services[f"gateway-{suffix}"]
    eg = services[f"egress-{suffix}"]
    ds = services[f"discovery-{suffix}"]
    pr = services[f"provisioner-{suffix}"]
    for svc in (gw, eg, ds, pr):
        assert svc.get("profiles") == [profile_name]
        assert not svc.get("ports")
        assert svc.get("read_only") is True
        assert svc.get("cap_drop") == ["ALL"]
        assert svc["image"] == gw["image"]
    assert pr["entrypoint"] == ["/provisioner"]
    assert pr["environment"]["PROJECT_TEMPLATE"] == proj_name
    assert eg["entrypoint"] == ["/egress"]
    assert ds["entrypoint"] == ["/mdns"]
    assert ds["network_mode"] == "host"
    assert "traefik.http.routers.vi-roam.entrypoints=web" in gw["labels"]
    assert "traefik.http.routers.vi-roam-remote-portal.entrypoints=web-internal" in gw["labels"]
    assert "traefik.http.services.vi-roam-remote-portal.loadbalancer.server.port=8082" in gw["labels"]
    assert "traefik.http.routers.vi-roam-remote-work.entrypoints=web-internal" in gw["labels"]

    inst_compose = yaml.safe_load((root / "projects" / proj_name / "docker-compose.yml").read_text(encoding="utf-8"))
    inst = inst_compose["services"]["roam"]
    assert not inst.get("ports")
    assert inst["network_mode"] == "none"
    assert inst["environment"]["VI_ROAM_VERSION"] == expected_version
    for vol in inst.get("volumes") or []:
        vol_str = vol if isinstance(vol, str) else f"{vol.get('source', '')}:{vol.get('target', '')}"
        assert "runtime-meta" not in vol_str and "/etc/vos" not in vol_str, f"privileged mount leaked to instance: {vol_str}"

spec = importlib.util.spec_from_file_location("verify_gateway", verify_path)
vg = importlib.util.module_from_spec(spec)
spec.loader.exec_module(vg)
bins = {"/gateway", "/mdns", "/egress", "/provisioner"}
vg.verify_compose_entrypoints(root / "docker-compose.yml", ["/gateway"], bins, arch="amd64")
vg.verify_compose_entrypoints(root / "docker-compose.yml", ["/gateway"], bins, arch="arm64")
PYVALIDATE

# Optional local Gateway binary/image verification (used on candidate build hosts).
if [[ -n "$VERIFY_LOCAL_GATEWAY" ]]; then
  verify_arch_image() {
    local target_arch=$1 env_key=$2
    local img
    img="$(grep "^${env_key}=" "$ENV_OUT" | cut -d= -f2-)"
    local args=(image "$img" --arch "$target_arch" --compose "$out/files/docker-compose.yml")
    if [[ "${GATEWAY_VERIFY_SKIP_EXEC:-0}" = 1 ]]; then
      args+=(--skip-exec)
    fi
    "$PYTHON_BIN" "${ROOT_DIR}/p0/gateway/verify-gateway.py" "${args[@]}"
  }
  case "$VERIFY_LOCAL_GATEWAY" in
    amd64) verify_arch_image amd64 GATEWAY_AMD_CPU_IMAGE ;;
    arm64) verify_arch_image arm64 GATEWAY_ARM_CPU_IMAGE ;;
    both)
      verify_arch_image amd64 GATEWAY_AMD_CPU_IMAGE
      verify_arch_image arm64 GATEWAY_ARM_CPU_IMAGE
      ;;
    *)
      echo "[ERROR] invalid --verify-local-gateway: ${VERIFY_LOCAL_GATEWAY}" >&2
      exit 2
      ;;
  esac
fi

# Step 4: Validate Compose syntax across all profiles and sub-projects when Docker is present.
if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  export VOS_HOST_GW_IP=172.20.0.1
  export VOS_APP_STORAGE_PATH=/tmp/vi-roam-check
  export VOS_PROJECT_DATA_PATH=/tmp/vi-roam-check/projects/vr-0123456789abcdef01234567
  export ROAM_HOST=vr-000000-01234567-roam.local:1180
  docker compose -p vi-roam-check -f "$out/files/docker-compose.yml" --profile amd-cpu config -q
  docker compose -p vi-roam-check -f "$out/files/docker-compose.yml" --profile arm-cpu config -q
  docker compose -p vr-0123456789abcdef01234567 -f "$out/files/projects/vi-roam-instance-amd/docker-compose.yml" config -q
  docker compose -p vr-0123456789abcdef01234567 -f "$out/files/projects/vi-roam-instance-arm/docker-compose.yml" config -q
elif [[ "${REQUIRE_DOCKER_CONFIG:-0}" = 1 ]]; then
  echo "[ERROR] docker compose is required when REQUIRE_DOCKER_CONFIG=1" >&2
  exit 1
fi

# Step 5: Package app.tar.gz, run offline startup/storage check, wrap in outer pull tar.
tar -C "$out/files" -czf "$out/app.tar.gz" \
  .env manifest.yml configs.yml routers.yml docker-compose.yml icon.png \
  README.en.md README.zh-CN.md README.zh-TW.md projects

"$PYTHON_BIN" "${ROOT_DIR}/scripts/check_offline.py" "$out/app.tar.gz"

mkdir -p "$DIST_DIR"
if [[ -z "$OUT_ARCHIVE" ]]; then
  OUT_ARCHIVE="${DIST_DIR}/vi-roam_${PACKAGE_VERSION}_pull.tar"
else
  mkdir -p "$(dirname "$OUT_ARCHIVE")"
fi

tar -C "$out" -cf "$OUT_ARCHIVE" app.tar.gz

"$PYTHON_BIN" - "$OUT_ARCHIVE" <<'PYARCHIVE'
import sys, tarfile
archive = sys.argv[1]
with tarfile.open(archive, "r:") as outer:
    names = outer.getnames()
    assert names == ["app.tar.gz"], f"outer archive must contain only app.tar.gz, got {names}"
    inner_f = outer.extractfile("app.tar.gz")
    assert inner_f is not None
    with tarfile.open(fileobj=inner_f, mode="r:gz") as inner:
        inner_names = set(inner.getnames())
        for req in (
            ".env",
            "manifest.yml",
            "configs.yml",
            "routers.yml",
            "docker-compose.yml",
            "icon.png",
            "README.en.md",
            "README.zh-CN.md",
            "README.zh-TW.md",
            "projects/vi-roam-instance-amd/docker-compose.yml",
            "projects/vi-roam-instance-arm/docker-compose.yml",
        ):
            assert req in inner_names, f"missing {req} in app.tar.gz"
print(f"[OK] verified pull package: {archive}")
PYARCHIVE

if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$OUT_ARCHIVE"
elif command -v shasum >/dev/null 2>&1; then
  shasum -a 256 "$OUT_ARCHIVE"
fi
