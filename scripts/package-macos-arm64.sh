#!/bin/sh
# Build an Apple Silicon release asset and its tap formula. Does not publish.
set -eu
usage() { printf 'Usage: sh %s MAJOR.MINOR.PATCH\n' "$0" >&2; exit 2; }
[ "$#" -eq 1 ] || usage
version=$1
case "$version" in ''|*[!0-9.]*) usage ;; esac
printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || usage
cd "$(dirname "$0")/.."
out="$PWD/dist/v$version"
asset="atc-$version-darwin-arm64.tar.gz"
mkdir -p dist
if [ -e "$out" ]; then
  printf 'Refusing to overwrite existing release directory: %s\n' "$out" >&2
  exit 1
fi
stage=$(mktemp -d "$PWD/dist/.arm64.XXXXXX")
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/package" "$stage/release" "$stage/release/Formula"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$stage/package/atc" ./cmd/atc
COPYFILE_DISABLE=1 tar -czf "$stage/release/$asset" -C "$stage/package" atc
(cd "$stage/release" && shasum -a 256 "$asset" > SHA256SUMS)
read -r checksum _ < "$stage/release/SHA256SUMS"
cat > "$stage/release/Formula/atc.rb" <<EOF
class Atc < Formula
  desc "Terminal board for supervising CLI coding agents"
  homepage "https://github.com/GiveMe-A-Name/atc"
  url "https://github.com/GiveMe-A-Name/atc/releases/download/v$version/$asset"
  version "$version"
  sha256 "$checksum"

  depends_on :macos
  depends_on arch: :arm64
  depends_on "neurosnap/tap/zmx"

  def install
    bin.install "atc"
  end

  test do
    assert_match "Status Indicators", shell_output("#{bin}/atc --help")
  end
end
EOF
mv "$stage/release" "$out"
printf 'Local release files: %s\n' "$out"
