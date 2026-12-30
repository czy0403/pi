#!/usr/bin/env bash
# Bump ictrek.app/VERSION (or keep current for initial release), verify repository
# and tag hygiene, and push ONLY the VOS CI trigger tag vos-vi-roam-v<version>.
# The GitHub Actions workflow creates the public v<version> tag and GitHub Release.
set -euo pipefail

APP_LABEL="vi-roam"
TAG_PREFIX="vos-vi-roam-v"
APP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION_FILE="${APP_DIR}/VERSION"
REPO_ROOT="$(git -C "$APP_DIR" rev-parse --show-toplevel)"

usage() {
  cat <<'EOF'
Usage:
  ./ictrek.app/scripts/update_version.sh [current|patch|minor|major|<X.Y.Z>] [--print] [--dry-run]

Arguments:
  current     Keep current ictrek.app/VERSION (useful for initial 0.1.0 release)
  patch       Bump patch version (default)
  minor       Bump minor version
  major       Bump major version
  <X.Y.Z>     Set explicit 3-part SemVer

Options:
  --print     Print target version and trigger tag without modifying git
  --dry-run   Run all git/tag checks and print actions without committing or pushing
  -h, --help  Show this help message
EOF
}

resolve_version() {
  local current="$1" spec="$2" major minor patch
  if [[ ! "$current" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "[ERROR] invalid current VERSION: ${current}" >&2
    exit 1
  fi
  IFS=. read -r major minor patch <<< "$current"
  case "$spec" in
    current) printf '%s\n' "$current" ;;
    patch) printf '%s.%s.%s\n' "$major" "$minor" "$((patch + 1))" ;;
    minor) printf '%s.%s.0\n' "$major" "$((minor + 1))" ;;
    major) printf '%s.0.0\n' "$((major + 1))" ;;
    *)
      if [[ "$spec" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        printf '%s\n' "$spec"
      else
        echo "[ERROR] invalid version bump/value: ${spec}" >&2
        usage >&2
        exit 2
      fi
      ;;
  esac
}

remote_tag_exists() {
  local tag="$1"
  git ls-remote --exit-code --tags origin "refs/tags/${tag}" >/dev/null 2>&1
}

SPEC=""
PRINT_ONLY=false
DRY_RUN=false
while (($# > 0)); do
  case "$1" in
    --print)
      PRINT_ONLY=true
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
    -*)
      echo "[ERROR] unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
    *)
      [[ -z "$SPEC" ]] || { echo "[ERROR] unexpected extra argument: $1" >&2; usage >&2; exit 2; }
      SPEC="$1"
      shift
      ;;
  esac
done
SPEC="${SPEC:-patch}"

[[ -r "$VERSION_FILE" ]] || { echo "[ERROR] missing ${VERSION_FILE}" >&2; exit 1; }
CURRENT_VERSION="$(tr -d '[:space:]' < "$VERSION_FILE")"
TARGET_VERSION="$(resolve_version "$CURRENT_VERSION" "$SPEC")"
TRIGGER_TAG="${TAG_PREFIX}${TARGET_VERSION}"
PUBLIC_TAG="v${TARGET_VERSION}"

if [[ "$PRINT_ONLY" == true ]]; then
  printf '%s %s\n' "$TARGET_VERSION" "$TRIGGER_TAG"
  exit 0
fi

cd "$REPO_ROOT"

if [[ -n "$(git status --porcelain)" ]]; then
  echo "[ERROR] worktree is not clean; commit or stash changes before releasing" >&2
  exit 1
fi

BRANCH="$(git symbolic-ref --quiet --short HEAD || true)"
if [[ -z "$BRANCH" ]]; then
  echo "[ERROR] release requires a checked-out branch (detached HEAD is not allowed)" >&2
  exit 1
fi

for tag in "$TRIGGER_TAG" "$PUBLIC_TAG"; do
  if git show-ref --verify --quiet "refs/tags/${tag}"; then
    echo "[ERROR] local tag already exists: ${tag}" >&2
    exit 1
  fi
  if remote_tag_exists "$tag"; then
    echo "[ERROR] remote tag already exists on origin: ${tag}" >&2
    exit 1
  fi
done

NEED_VERSION_COMMIT=false
if [[ "$TARGET_VERSION" != "$CURRENT_VERSION" ]]; then
  NEED_VERSION_COMMIT=true
fi

if [[ "$DRY_RUN" == true ]]; then
  echo "[DRY-RUN] branch=${BRANCH} current=${CURRENT_VERSION} target=${TARGET_VERSION}"
  if [[ "$NEED_VERSION_COMMIT" == true ]]; then
    echo "[DRY-RUN] write ${VERSION_FILE} -> ${TARGET_VERSION} and commit 'chore(${APP_LABEL}): release VOS ${APP_LABEL} ${TARGET_VERSION}'"
  else
    echo "[DRY-RUN] version unchanged (${TARGET_VERSION}); no empty commit will be created"
  fi
  echo "[DRY-RUN] create local tag ${TRIGGER_TAG} (public tag ${PUBLIC_TAG} will be created by CI)"
  if [[ "$NEED_VERSION_COMMIT" == true ]]; then
    echo "[DRY-RUN] git push --atomic origin ${BRANCH} ${TRIGGER_TAG}"
  else
    echo "[DRY-RUN] git push origin ${TRIGGER_TAG}"
  fi
  exit 0
fi

if [[ "$NEED_VERSION_COMMIT" == true ]]; then
  printf '%s\n' "$TARGET_VERSION" > "$VERSION_FILE"
  git add -- "$VERSION_FILE"
  git diff --cached --check
  git commit -m "chore(${APP_LABEL}): release VOS ${APP_LABEL} ${TARGET_VERSION}"
fi

git tag "$TRIGGER_TAG"
if [[ "$NEED_VERSION_COMMIT" == true ]]; then
  git push --atomic origin "$BRANCH" "$TRIGGER_TAG"
else
  git push origin "$TRIGGER_TAG"
fi

echo "Pushed ${TRIGGER_TAG}. GitHub Actions will build the pull tar and create release ${PUBLIC_TAG}."
