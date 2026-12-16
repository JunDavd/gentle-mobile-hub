#!/bin/sh
# Install the gentle-mobile-hub server binary on macOS or Linux.
#
#   curl -fsSL https://github.com/JunDavd/gentle-mobile-hub/releases/latest/download/install.sh | sh
#
# Environment:
#   VERSION        Release tag to install, for example v0.2.0 (default: latest).
#   INSTALL_DIR    Destination directory (default: $HOME/.local/bin). No sudo is used.
#   GENTLE_MOBILE_HUB_DOWNLOAD_BASE
#                  Replace the release download URL (assets are read from "$BASE/<asset>").
#                  Accepts http(s)://, file:// or a local directory. Used for mirrors and tests.
#   GENTLE_MOBILE_HUB_UNAME_S, GENTLE_MOBILE_HUB_UNAME_M
#                  Test-only overrides for `uname -s` and `uname -m`.
#
# The binary is verified against the release SHA256SUMS before it is installed.
# A failed download or verification leaves any existing installation untouched.
set -eu

REPO="JunDavd/gentle-mobile-hub"
BIN="gentle-mobile-hub"

say() { printf '%s\n' "$*"; }
die() { printf 'gentle-mobile-hub install: %s\n' "$*" >&2; exit 1; }

uname_s=${GENTLE_MOBILE_HUB_UNAME_S:-$(uname -s)}
uname_m=${GENTLE_MOBILE_HUB_UNAME_M:-$(uname -m)}

case "$uname_s" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) die "unsupported operating system: $uname_s (use install.ps1 on Windows)" ;;
esac
case "$uname_m" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) die "unsupported architecture: $uname_m (supported: amd64, arm64)" ;;
esac

asset="$BIN-$os-$arch"
version=${VERSION:-latest}
if [ -n "${GENTLE_MOBILE_HUB_DOWNLOAD_BASE:-}" ]; then
	base=${GENTLE_MOBILE_HUB_DOWNLOAD_BASE%/}
elif [ "$version" = "latest" ]; then
	base="https://github.com/$REPO/releases/latest/download"
else
	case "$version" in v*) tag=$version ;; *) tag="v$version" ;; esac
	base="https://github.com/$REPO/releases/download/$tag"
fi
install_dir=${INSTALL_DIR:-"$HOME/.local/bin"}

tmp=$(mktemp -d 2>/dev/null || mktemp -d -t gentle-mobile-hub)
staged=""
cleanup() {
	rm -rf "$tmp"
	if [ -n "$staged" ]; then rm -f "$staged"; fi
}
trap cleanup EXIT
trap 'exit 1' INT TERM

fetch() { # $1 asset name, $2 output file
	case "$base" in
		http://* | https://* | file://*)
			if command -v curl >/dev/null 2>&1; then
				curl -fsSL --proto '=https,file,http' -o "$2" "$base/$1" || die "download failed: $base/$1"
			elif command -v wget >/dev/null 2>&1; then
				case "$base" in file://*) cp "${base#file://}/$1" "$2" 2>/dev/null || die "download failed: $base/$1" ;;
				*) wget -q -O "$2" "$base/$1" || die "download failed: $base/$1" ;; esac
			else
				die "curl or wget is required"
			fi
			;;
		*) cp "$base/$1" "$2" 2>/dev/null || die "download failed: $base/$1" ;;
	esac
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d' ' -f1
	else
		die "sha256sum or shasum is required to verify the download"
	fi
}

say "Downloading $asset ($version)..."
fetch "$asset" "$tmp/$asset"
fetch SHA256SUMS "$tmp/SHA256SUMS"

expected=$(awk -v f="$asset" '{ name = $2; sub(/^\*/, "", name); if (name == f) { print $1; exit } }' "$tmp/SHA256SUMS")
[ -n "$expected" ] || die "SHA256SUMS has no entry for $asset; refusing to install"
actual=$(sha256_of "$tmp/$asset")
expected_lc=$(printf '%s' "$expected" | tr 'A-F' 'a-f')
[ "$actual" = "$expected_lc" ] || die "checksum mismatch for $asset (expected $expected_lc, got $actual); refusing to install"
say "Checksum verified."

mkdir -p "$install_dir" || die "cannot create $install_dir"
staged="$install_dir/.$BIN.$$.tmp"
cp "$tmp/$asset" "$staged" || die "cannot write to $install_dir"
chmod 0755 "$staged"
# Run the staged copy from the destination before replacing anything, so a binary that
# cannot execute there (noexec mount, wrong platform) never overwrites a working install.
"$staged" version || die "the downloaded binary does not run from $install_dir; the existing installation was left untouched"
mv -f "$staged" "$install_dir/$BIN" || die "cannot install to $install_dir/$BIN"
staged=""
say "Installed $install_dir/$BIN"

case ":${PATH:-}:" in
	*":$install_dir:"*) ;;
	*) say "Add $install_dir to your PATH, for example: export PATH=\"$install_dir:\$PATH\"" ;;
esac
say "Next: run '$BIN doctor' to check Xcode, the Android SDK, agent-device and expo-device-hub."
