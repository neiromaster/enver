#!/usr/bin/env bash
set -euo pipefail

# One-line installer for enver (macOS/Linux). Review this script before
# piping it to bash:
#   https://github.com/neiromaster/enver/blob/main/scripts/install.sh
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/neiromaster/enver/main/scripts/install.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/neiromaster/enver/main/scripts/install.sh | bash -s -- v0.9.1
#
# Env:
#   ENVER_VERSION      tag to install (default: latest release)
#   ENVER_INSTALL_DIR  install dir (default: ~/.local/bin)
#
# No sudo: installs into the user's own directory.

REPO="neiromaster/enver"
BASE="https://github.com/${REPO}/releases/download"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$os" in
  darwin|linux) ;;
  *) echo "enver: unsupported OS $os — use npm install -g @enver-go/enver or a release zip" >&2; exit 1 ;;
esac

arch="$(uname -m)"
case "$arch" in
  aarch64|arm64) arch="arm64" ;;
  x86_64|x86-64|amd64) arch="amd64" ;;
  *) echo "enver: unsupported arch $arch — use npm install -g @enver-go/enver or a release zip" >&2; exit 1 ;;
esac

version="${ENVER_VERSION:-${1:-}}"
pinned="$version"
if [[ -z "$version" ]]; then
  echo "enver: resolving the latest release..." >&2
  version="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" |
    grep -o '"tag_name":[[:space:]]*"[^"]*"' | head -1 | cut -d'"' -f4)"
fi

if [[ -z "$version" ]]; then
  echo "enver: could not resolve the latest release" >&2
  exit 1
fi
[[ "$version" == v* ]] || version="v$version"

install_dir="${ENVER_INSTALL_DIR:-${HOME:-}/.local/bin}"
if command -v realpath >/dev/null 2>&1 && realpath -m . >/dev/null 2>&1; then
  install_dir="$(realpath -m "$install_dir")"
elif [[ "$install_dir" != /* ]]; then
  install_dir="$PWD/$install_dir"
fi

if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "enver: invalid release tag" >&2
  exit 1
fi

# An explicit pin also permits a repair or a downgrade. The latest endpoint
# only returns stable releases, so compare numeric cores before prereleases.
if [[ -z "$pinned" && -x "$install_dir/enver" ]]; then
  current="$("$install_dir/enver" --version)"
  if [[ ! "$current" =~ ^enver\ version\ v?([0-9]+\.[0-9]+\.[0-9]+)(-[0-9A-Za-z.-]+)?(\ |$) ]]; then
    echo "enver: unknown installed version; set ENVER_VERSION to replace it" >&2
    exit 1
  fi
  core="${BASH_REMATCH[1]}"
  if [[ "$version" == "v$core" && -z "${BASH_REMATCH[2]:-}" ]]; then
    echo "enver: $version is up to date" >&2
    exit 0
  fi
  if awk -v old="$core" -v new="${version#v}" 'BEGIN {
    split(old, a, /[.]/); split(new, b, /[.]/)
    for (i = 1; i <= 3; i++) if (a[i]+0 != b[i]+0) exit !(a[i]+0 > b[i]+0)
    exit 1
  }'; then
    echo "enver: installed version is newer than $version; set ENVER_VERSION to downgrade" >&2
    exit 1
  fi
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

archive="enver_${version#v}_${os}_${arch}.tar.gz"
echo "enver: downloading ${BASE}/${version}/${archive}..." >&2
curl -fsSL "${BASE}/${version}/${archive}" -o "$work/$archive"
curl -fsSL "${BASE}/${version}/checksums.txt" -o "$work/checksums.txt"

expected="$(awk -v a="$archive" '$2==a {print $1}' "$work/checksums.txt")"
if [[ -z "$expected" ]]; then
  echo "enver: checksums.txt has no entry for $archive" >&2
  exit 1
fi
actual="$(sha256sum "$work/$archive" 2>/dev/null || shasum -a 256 "$work/$archive")"
actual="${actual%% *}"
if [[ "$actual" != "$expected" ]]; then
  echo "enver: checksum mismatch for $archive" >&2
  exit 1
fi

workflow="$REPO/.github/workflows/release.yml"
if command -v gh >/dev/null 2>&1; then
  gh attestation verify "$work/$archive" -R "$REPO" \
    --source-ref "refs/tags/$version" --signer-workflow "$workflow"
elif command -v cosign >/dev/null 2>&1; then
  bundle=checksums.txt.sigstore.json
  curl -fsSL "${BASE}/${version}/$bundle" -o "$work/$bundle"
  cosign verify-blob --bundle "$work/$bundle" \
    --certificate-identity "https://github.com/$workflow@refs/tags/$version" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com "$work/checksums.txt"
else
  echo "enver: signature not verified (install gh or cosign to verify)" >&2
fi

mkdir -p "$install_dir"
# Extract into the work dir and swap by rename: a mid-extract failure must
# never leave a truncated binary in the install dir, and rename lets a
# running enver keep its inode instead of failing with ETXTBSY.
tar -xzf "$work/$archive" -C "$work" enver
install -m 755 "$work/enver" "$install_dir/.enver.new"
mv -f "$install_dir/.enver.new" "$install_dir/enver"

"$install_dir/enver" --version >&2
if ! command -v enver >/dev/null 2>&1; then
  echo "enver: add $install_dir to your PATH (export PATH=\"$install_dir:\$PATH\")" >&2
fi
