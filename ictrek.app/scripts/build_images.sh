#!/usr/bin/env bash
# Build, verify, optionally push, and optionally register Vi Roam service images
# (vi-roam-gateway and vi-roam) for official releases or candidate checks.
#
# Does NOT modify ictrek.app/VERSION and does NOT push or update Feishu unless
# --push and --feishu are explicitly passed.
set -euo pipefail

APP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO_ROOT="$(cd "${APP_DIR}/.." && pwd)"
VERSION_FILE="${APP_DIR}/VERSION"

TARGET=""
COMPONENT="all"
VERSION=""
TAG=""
REGISTRY="swr.cn-southwest-2.myhuaweicloud.com/ictrek"
PUSH=false
FEISHU=false
FEISHU_ONLY=false
SHEETS=()
COMMIT_SHA="${COMMIT_ID_ARG:-}"
TOOLS_IMAGE="vi-roam-tools:bookworm-slim"
SKIP_TOOLS_BUILD=false
ALLOW_CROSS=false
DRY_RUN=false

usage() {
  cat <<'EOF'
Usage:
  ./ictrek.app/scripts/build_images.sh --target amd|arm [options]

Options:
  --target amd|arm              Target architecture (required)
  --component all|gateway|instance
                                Component selection (default: all)
  --gateway-only                Shortcut for --component gateway
  --instance-only               Shortcut for --component instance
  --version <semver>            Product version for IMAGE_VERSION/default tag (default: ictrek.app/VERSION)
  --tag <image-tag>             Immutable image tag (default: <target>_<version>)
  --registry <prefix>           Registry prefix (default: swr.cn-southwest-2.myhuaweicloud.com/ictrek)
  --push                        Push verified images and confirm with docker manifest inspect
  --feishu                      Record verified pushed tags in Feishu (requires --push or --feishu-only)
  --feishu-only                 Skip build/push; verify remote manifest and register in Feishu
  --sheet <name>                Target Feishu sheet (repeatable or comma-separated)
                                Defaults: amd -> AMD_with_cuda, arm -> ARM_with_cuda
  --commit <sha>                Source commit SHA for OCI revision label
  --tools-image <ref>           Reusable tools base image tag (default: vi-roam-tools:bookworm-slim)
  --skip-tools-build            Reuse existing --tools-image without rebuilding Toolchain.Dockerfile
  --allow-cross                 Allow target architecture mismatch with current host uname -m
  --dry-run                     Validate options and print planned commands without executing
  -h, --help                    Show this help message
EOF
}

add_sheets() {
  local raw="$1" item
  IFS=',' read -r -a items <<< "$raw"
  for item in "${items[@]}"; do
    item="${item//[[:space:]]/}"
    [[ -n "$item" ]] && SHEETS+=("$item")
  done
}

while (($# > 0)); do
  case "$1" in
    --target)
      (($# >= 2)) || { usage >&2; exit 2; }
      TARGET="$2"
      shift 2
      ;;
    --component)
      (($# >= 2)) || { usage >&2; exit 2; }
      COMPONENT="$2"
      shift 2
      ;;
    --gateway-only)
      COMPONENT="gateway"
      shift
      ;;
    --instance-only)
      COMPONENT="instance"
      shift
      ;;
    --version)
      (($# >= 2)) || { usage >&2; exit 2; }
      VERSION="$2"
      shift 2
      ;;
    --tag)
      (($# >= 2)) || { usage >&2; exit 2; }
      TAG="$2"
      shift 2
      ;;
    --registry)
      (($# >= 2)) || { usage >&2; exit 2; }
      REGISTRY="${2%/}"
      shift 2
      ;;
    --push)
      PUSH=true
      shift
      ;;
    --feishu)
      FEISHU=true
      shift
      ;;
    --feishu-only)
      FEISHU_ONLY=true
      FEISHU=true
      shift
      ;;
    --sheet)
      (($# >= 2)) || { usage >&2; exit 2; }
      add_sheets "$2"
      shift 2
      ;;
    --commit)
      (($# >= 2)) || { usage >&2; exit 2; }
      COMMIT_SHA="$2"
      shift 2
      ;;
    --tools-image)
      (($# >= 2)) || { usage >&2; exit 2; }
      TOOLS_IMAGE="$2"
      shift 2
      ;;
    --skip-tools-build)
      SKIP_TOOLS_BUILD=true
      shift
      ;;
    --allow-cross)
      ALLOW_CROSS=true
      shift
      ;;
    --dry-run)
      DRY_RUN=true
      shift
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

case "$TARGET" in
  amd)
    GO_ARCH="amd64"
    EXPECTED_UNAME="x86_64"
    DEFAULT_SHEET="AMD_with_cuda"
    ;;
  arm)
    GO_ARCH="arm64"
    EXPECTED_UNAME="aarch64"
    DEFAULT_SHEET="ARM_with_cuda"
    ;;
  *)
    echo "[ERROR] --target must be amd or arm" >&2
    usage >&2
    exit 2
    ;;
esac

case "$COMPONENT" in
  all|gateway|instance) ;;
  *)
    echo "[ERROR] --component must be all, gateway, or instance" >&2
    exit 2
    ;;
esac

if [[ "$FEISHU" == true && "$PUSH" == false && "$FEISHU_ONLY" == false ]]; then
  echo "[ERROR] --feishu requires --push or --feishu-only (refusing to record unpushed tags)" >&2
  exit 2
fi

if [[ "$DRY_RUN" == false && "$FEISHU_ONLY" == false && "$ALLOW_CROSS" == false ]]; then
  ACTUAL_UNAME="$(uname -m)"
  if [[ "$ACTUAL_UNAME" != "$EXPECTED_UNAME" ]]; then
    echo "[ERROR] target ${TARGET} requires ${EXPECTED_UNAME} host, found ${ACTUAL_UNAME}" >&2
    exit 1
  fi
fi

if [[ -z "$VERSION" ]]; then
  [[ -r "$VERSION_FILE" ]] || { echo "[ERROR] missing ${VERSION_FILE} and --version not set" >&2; exit 1; }
  VERSION="$(tr -d '[:space:]' < "$VERSION_FILE")"
fi

if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+([+-][0-9A-Za-z.-]+)?$ ]]; then
  echo "[ERROR] invalid SemVer version: ${VERSION}" >&2
  exit 2
fi

if [[ -z "$TAG" ]]; then
  TAG="${TARGET}_${VERSION}"
fi

if [[ ! "$TAG" =~ ^[A-Za-z0-9._+-]+$ || "${TAG,,}" == "latest" ]]; then
  echo "[ERROR] invalid or mutable image tag: ${TAG}" >&2
  exit 2
fi

if [[ -z "$REGISTRY" ]]; then
  echo "[ERROR] --registry must not be empty" >&2
  exit 2
fi

if ((${#SHEETS[@]} == 0)); then
  SHEETS=("$DEFAULT_SHEET")
fi

if [[ -z "$COMMIT_SHA" ]]; then
  COMMIT_SHA="$(git -C "$REPO_ROOT" rev-parse HEAD 2>/dev/null || echo "unknown")"
fi

COMPONENTS=()
case "$COMPONENT" in
  all) COMPONENTS=("vi-roam-gateway" "vi-roam") ;;
  gateway) COMPONENTS=("vi-roam-gateway") ;;
  instance) COMPONENTS=("vi-roam") ;;
esac

echo "[INFO] target=${TARGET} arch=${GO_ARCH} version=${VERSION} tag=${TAG} commit=${COMMIT_SHA}"
echo "[INFO] components=${COMPONENTS[*]} registry=${REGISTRY} push=${PUSH} feishu=${FEISHU} feishu_only=${FEISHU_ONLY} sheets=${SHEETS[*]}"

run_cmd() {
  if [[ "$DRY_RUN" == true ]]; then
    printf '[DRY-RUN]'
    printf ' %q' "$@"
    printf '\n'
  else
    "$@"
  fi
}

build_gateway() {
  local image="${REGISTRY}/vi-roam-gateway:${TAG}"
  echo "[STEP] Build and verify ${image} (${GO_ARCH})"
  run_cmd bash "${APP_DIR}/p0/gateway/build-gateway.sh" --arch "$GO_ARCH" "$image"
  if [[ "$DRY_RUN" == false ]]; then
    docker image inspect --format 'gateway image_id={{.Id}} arch={{.Architecture}} size={{.Size}}' "$image"
  fi
}

build_instance() {
  local image="${REGISTRY}/vi-roam:${TAG}"
  echo "[STEP] Build and verify ${image} (${GO_ARCH})"
  if [[ "$SKIP_TOOLS_BUILD" == false ]]; then
    if [[ "$DRY_RUN" == true ]]; then
      echo "[DRY-RUN] docker build -t ${TOOLS_IMAGE} - < ${APP_DIR}/p0/instance/Toolchain.Dockerfile"
    else
      DOCKER_BUILDKIT=1 docker build -t "$TOOLS_IMAGE" - < "${APP_DIR}/p0/instance/Toolchain.Dockerfile"
    fi
  fi
  run_cmd env DOCKER_BUILDKIT=1 docker build \
    -f "${APP_DIR}/p0/instance/Dockerfile" \
    --build-arg "BASE=${TOOLS_IMAGE}" \
    --build-arg "IMAGE_VERSION=${VERSION}" \
    --label "org.opencontainers.image.revision=${COMMIT_SHA}" \
    --label "com.ictrek.vi-roam.version=${VERSION}" \
    -t "$image" \
    "$REPO_ROOT"
  if [[ "$DRY_RUN" == true ]]; then
    echo "[DRY-RUN] docker run --rm -i --pull=never --init --network none --cap-drop ALL --security-opt no-new-privileges:true --tmpfs /bridge:uid=1000,gid=1000,mode=700 --entrypoint sh ${image} -s < ${APP_DIR}/p0/instance/verify-runtime.sh"
  else
    docker image inspect --format 'instance image_id={{.Id}} arch={{.Architecture}} size={{.Size}}' "$image"
    docker run --rm -i --pull=never --init --network none --cap-drop ALL \
      --security-opt no-new-privileges:true --tmpfs /bridge:uid=1000,gid=1000,mode=700 \
      --entrypoint sh "$image" -s < "${APP_DIR}/p0/instance/verify-runtime.sh"
  fi
}

if [[ "$FEISHU_ONLY" == false ]]; then
  for comp in "${COMPONENTS[@]}"; do
    case "$comp" in
      vi-roam-gateway) build_gateway ;;
      vi-roam) build_instance ;;
    esac
  done
fi

if [[ "$PUSH" == true ]]; then
  for comp in "${COMPONENTS[@]}"; do
    image="${REGISTRY}/${comp}:${TAG}"
    echo "[STEP] Push ${image}"
    run_cmd docker push "$image"
  done
fi

if [[ "$PUSH" == true || "$FEISHU_ONLY" == true ]]; then
  for comp in "${COMPONENTS[@]}"; do
    image="${REGISTRY}/${comp}:${TAG}"
    echo "[STEP] Verify pullable manifest ${image}"
    if [[ "$DRY_RUN" == true ]]; then
      echo "[DRY-RUN] docker manifest inspect ${image}"
    else
      docker manifest inspect "$image" >/dev/null
    fi
  done
fi

if [[ "$FEISHU" == true ]]; then
  for sheet in "${SHEETS[@]}"; do
    for comp in "${COMPONENTS[@]}"; do
      repo="${REGISTRY}/${comp}"
      args=(
        python3 "${APP_DIR}/scripts/feishu_release.py"
        --sheet "$sheet"
        --component "$comp"
        --repository "$repo"
        --tag "$TAG"
      )
      if [[ "$DRY_RUN" == true ]]; then
        args+=(--dry-run)
      fi
      echo "[STEP] Record ${comp}:${TAG} in Feishu sheet ${sheet}"
      "${args[@]}"
    done
  done
fi

echo "[OK] build_images completed (target=${TARGET}, tag=${TAG}, components=${COMPONENTS[*]})"
