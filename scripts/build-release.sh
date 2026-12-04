#!/bin/sh
set -eu
if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo "usage: sh scripts/build-release.sh OUTPUT_DIRECTORY [VERSION]" >&2
  exit 2
fi
mkdir -p "$1"
output=$(cd "$1" && pwd)
cd "$(dirname "$0")/.."
version=${2:-dev}
if [ "$#" -eq 2 ] && ! printf '%s\n' "$2" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
  echo "release version must use MAJOR.MINOR.PATCH" >&2
  exit 2
fi
temp=$(mktemp -d)
trap 'rm -rf "$temp"' EXIT
mkdir -p "$temp/bin" "$temp/dist"
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${target%/*}
  arch=${target#*/}
  archive=khajaane_${version}_${os}_${arch}.tar.gz
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "-X main.version=$version" -o "$temp/bin/khajaane" .
  tar -czf "$temp/dist/$archive" -C "$temp/bin" khajaane
done
tar -czf "$temp/dist/khajaane_skills.tar.gz" -C skills khajaane khajaane-operator
(
  cd "$temp/dist"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum ./*.tar.gz | sed 's|  ./|  |' > SHA256SUMS
  else
    shasum -a 256 ./*.tar.gz | sed 's|  ./|  |' > SHA256SUMS
  fi
)
cp "$temp/dist/"* "$output/"
