#!/bin/sh
# Build the release archives and their checksums.
# Usage: scripts/build-release.sh <version> <out-dir>
set -eu

version=${1:?usage: build-release.sh <version> <out-dir>}
out=${2:?usage: build-release.sh <version> <out-dir>}
case $version in
	v[0-9]*) ;;
	*) echo "build-release.sh: the version must look like v1.2.3, got: $version" >&2; exit 2 ;;
esac
case $version in
	*[!A-Za-z0-9._+-]*) echo "build-release.sh: the version has characters outside A-Z a-z 0-9 . _ + -" >&2; exit 2 ;;
esac
mkdir -p "$out"
out=$(cd "$out" && pwd)

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
	os=${target%/*}
	arch=${target#*/}
	name=ghm_${version}_${os}_${arch}
	stage=$(mktemp -d)
	mkdir "$stage/$name"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch \
		go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$stage/$name/ghm" ./cmd/ghm
	cp README.md "$stage/$name/"
	tar -C "$stage" -czf "$out/$name.tar.gz" "$name"
	rm -rf "$stage"
done

(cd "$out" && if command -v sha256sum >/dev/null; then sha256sum ./*.tar.gz; else shasum -a 256 ./*.tar.gz; fi | sed 's# \./# #' >checksums.txt)
