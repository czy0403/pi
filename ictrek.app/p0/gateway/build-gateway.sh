#!/usr/bin/env bash
# Canonical static build and verification pipeline for Vi Roam Gateway images.
set -euo pipefail

script_dir=$(cd "$(dirname "$0")" && pwd)
p0_dir=$(cd "$script_dir/.." && pwd)
app_dir=$(cd "$p0_dir/.." && pwd)

usage() {
  cat <<'EOF' >&2
Usage: build-gateway.sh [--arch arm64|amd64] [--skip-exec] [--no-test] <image-tag>
EOF
  exit 2
}

arch=""
skip_exec=0
run_tests=1
image=""

while (($# > 0)); do
  case "$1" in
    --arch)
      (($# >= 2)) || usage
      arch="$2"
      shift 2
      ;;
    --skip-exec)
      skip_exec=1
      shift
      ;;
    --no-test)
      run_tests=0
      shift
      ;;
    -h|--help)
      usage
      ;;
    -*)
      echo "unknown option: $1" >&2
      usage
      ;;
    *)
      [[ -z "$image" ]] || usage
      image="$1"
      shift
      ;;
  esac
done

[[ -n "$image" ]] || usage

if [[ -z "$arch" ]]; then
  raw_arch=$(docker info --format '{{.Architecture}}' 2>/dev/null || uname -m)
  case "$raw_arch" in
    arm64|aarch64) arch=arm64 ;;
    amd64|x86_64) arch=amd64 ;;
    *) echo "unsupported host architecture: $raw_arch (pass --arch)" >&2; exit 1 ;;
  esac
fi

case "$arch" in
  arm64|amd64) ;;
  *) echo "unsupported --arch: $arch (expected arm64 or amd64)" >&2; exit 1 ;;
esac

host_arch=$(uname -m)
case "$host_arch" in
  arm64|aarch64) host_arch=arm64 ;;
  amd64|x86_64) host_arch=amd64 ;;
esac

GO_BIN=${GO_BIN:-}
if [[ -z "$GO_BIN" ]]; then
  if command -v go >/dev/null 2>&1; then
    GO_BIN=$(command -v go)
  elif [[ -x "$HOME/.local/go/bin/go" ]]; then
    GO_BIN="$HOME/.local/go/bin/go"
  elif [[ -x /usr/local/go/bin/go ]]; then
    GO_BIN=/usr/local/go/bin/go
  else
    echo "go compiler not found (set GO_BIN or add go to PATH)" >&2
    exit 1
  fi
fi

echo "building $image for linux/$arch using $("$GO_BIN" version)"

stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

mkdir -p "$stage/src/gateway" "$stage/src/discovery" "$stage/src/egress" "$stage/src/provisioner" \
  "$stage/ctx/fonts" "$stage/ctx/run"

cp -R "$p0_dir/gateway/." "$stage/src/gateway/"
rm -f "$stage/src/gateway/gateway" "$stage/src/gateway/mdns" "$stage/src/gateway/egress" "$stage/src/gateway/provisioner"
cp -R "$p0_dir/discovery/." "$stage/src/discovery/"
cp "$p0_dir/egress/main.go" "$p0_dir/egress/main_test.go" "$stage/src/egress/"
cp "$p0_dir/provisioner/main.go" "$p0_dir/provisioner/main_test.go" "$stage/src/provisioner/"

build_go() {
  local workdir=$1 out=$2 target=$3
  shift 3
  (
    cd "$workdir"
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 "$GO_BIN" build -trimpath "$@" -o "$out" "$target"
  )
  chmod 0755 "$out"
}

if [[ ! -f "$stage/src/gateway/go.sum" ]]; then
  echo "note: p0/gateway/go.sum is absent; resolving indirect module metadata in staging directory only" >&2
  (cd "$stage/src/gateway" && "$GO_BIN" mod tidy)
fi

if ((run_tests)); then
  echo "running go vet..."
  (cd "$stage/src/gateway" && "$GO_BIN" vet ./...)
  (cd "$stage/src/discovery" && "$GO_BIN" vet ./...)
  (cd "$stage/src/egress" && "$GO_BIN" vet main.go main_test.go)
  (cd "$stage/src/provisioner" && "$GO_BIN" vet main.go main_test.go)

  if [[ "$host_arch" == "$arch" ]]; then
    test_flags=()
    if command -v gcc >/dev/null 2>&1 || command -v cc >/dev/null 2>&1; then
      test_flags=(-race)
    fi
    echo "running go test ${test_flags[*]:-}..."
    (cd "$stage/src/gateway" && "$GO_BIN" test "${test_flags[@]}" ./...)
    (cd "$stage/src/discovery" && "$GO_BIN" test "${test_flags[@]}" ./...)
    (cd "$stage/src/egress" && "$GO_BIN" test "${test_flags[@]}" main.go main_test.go)
    (cd "$stage/src/provisioner" && "$GO_BIN" test "${test_flags[@]}" main.go main_test.go)
  else
    echo "skipping go test on cross-arch build (host=$host_arch target=$arch)"
  fi
fi

# All four services run inside FROM scratch and MUST be statically linked with CGO_ENABLED=0.
build_go "$stage/src/gateway" "$stage/ctx/gateway" . -mod=readonly
build_go "$stage/src/discovery" "$stage/ctx/mdns" . -mod=readonly
build_go "$stage/src/egress" "$stage/ctx/egress" main.go
build_go "$stage/src/provisioner" "$stage/ctx/provisioner" main.go

cp "$script_dir/Dockerfile" "$stage/ctx/Dockerfile"
cp "$script_dir/fonts/niphra-sans.txt" "$stage/ctx/fonts/niphra-sans.txt"

python3 "$script_dir/verify-gateway.py" binaries "$stage/ctx" --arch "$arch"

docker build --platform "linux/$arch" --network=none -t "$image" "$stage/ctx"

verify_args=(image "$image" --arch "$arch" --compose "$app_dir/src/docker-compose.yml")
if ((skip_exec)); then
  verify_args+=(--skip-exec)
fi
python3 "$script_dir/verify-gateway.py" "${verify_args[@]}"

docker image inspect --format 'image_id={{.Id}} arch={{.Architecture}} size={{.Size}}' "$image"
