#!/bin/sh
# Install ghm from a GitHub Release.
#
#   curl -fsSL https://raw.githubusercontent.com/kosuke9809/ghm/main/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/kosuke9809/ghm/main/install.sh | sh -s -- v0.2.0
#
# The version is the first argument, or $GHM_VERSION; without either, the latest release.
# $GHM_INSTALL_DIR sets where ghm goes (default: ~/.local/bin).
# $GHM_DOWNLOAD_BASE replaces https://github.com/kosuke9809/ghm/releases/download (for tests).
#
# The archive is checked against checksums.txt from the same release. That catches a broken
# download; it is not a signature.
set -eu

repo=kosuke9809/ghm
base=${GHM_DOWNLOAD_BASE:-https://github.com/$repo/releases/download}
dir=${GHM_INSTALL_DIR:-${HOME:?HOME is not set}/.local/bin}
version=${1:-${GHM_VERSION:-}}

say() { printf 'ghm install: %s\n' "$*" >&2; }
die() { say "$*"; exit 1; }

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v tar >/dev/null 2>&1 || die "tar is required"
if command -v sha256sum >/dev/null 2>&1; then
	sum() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sum() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	die "sha256sum or shasum is required"
fi

case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) die "unsupported OS: $(uname -s) (Linux and macOS only)" ;;
esac
case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) die "unsupported CPU: $(uname -m) (amd64 and arm64 only)" ;;
esac

if [ -z "$version" ]; then
	# /releases/latest redirects to /releases/tag/<version>; no API token is needed.
	url=$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
		die "could not look up the latest release"
	version=${url##*/}
fi
case $version in
	v[0-9]*) ;;
	*) die "the version must look like v1.2.3, got: $version" ;;
esac
case $version in
	*[!A-Za-z0-9._+-]*) die "the version has characters outside A-Z a-z 0-9 . _ + -" ;;
esac

name=ghm_${version}_${os}_${arch}
tmp=$(mktemp -d) || die "could not make a temporary directory"
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

say "downloading $name"
curl -fsSL -o "$tmp/$name.tar.gz" "$base/$version/$name.tar.gz" || die "could not download $base/$version/$name.tar.gz"
curl -fsSL -o "$tmp/checksums.txt" "$base/$version/checksums.txt" || die "could not download checksums.txt"

want=$(awk -v f="$name.tar.gz" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$want" ] || die "checksums.txt has no entry for $name.tar.gz"
got=$(sum "$tmp/$name.tar.gz")
[ "$got" = "$want" ] || die "checksum mismatch for $name.tar.gz (wanted $want, got $got)"

tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
[ -f "$tmp/$name/ghm" ] || die "the archive has no ghm binary"
mkdir -p "$dir"
install -m 755 "$tmp/$name/ghm" "$dir/ghm"
say "installed $version to $dir/ghm"

case :$PATH: in
	*":$dir:"*) ;;
	*) say "$dir is not in PATH; add it, for example: export PATH=\"$dir:\$PATH\"" ;;
esac
say "next: run 'ghm doctor' to check your git credentials"
