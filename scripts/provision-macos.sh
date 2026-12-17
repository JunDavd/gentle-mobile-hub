#!/bin/bash
# Provision an EC2 Mac (or any Apple Silicon Mac) to run gentle-mobile-hub with
# iOS Simulators and Android Emulators. Idempotent: re-run it safely.
#
#   bash provision-macos.sh                       # as ec2-user, from an SSM or SSH session
#   PROVISION_DRY_RUN=1 bash provision-macos.sh   # print the plan, run nothing
#
# Optional environment (values that carry credentials are never printed):
#   XCODE_XIP_URL      https URL of an Xcode .xip (for example an S3 presigned URL).
#                      Without it, Xcode must be installed manually (needs an Apple ID).
#   XCODE_XIP_SHA256   Expected SHA-256 of that .xip.
#   VERSION            gentle-mobile-hub release to install (default: latest).
#   GMH_BINARY_URL     https URL of a gentle-mobile-hub-darwin-arm64 binary (pre-release testing).
#   GMH_BINARY_SHA256  Required with GMH_BINARY_URL.
#   TS_AUTHKEY         Tailscale auth key for a non-interactive `tailscale up`. It is passed to
#                      tailscale through a private temporary file, never on the command line.
#                      Read it without echo: read -rs TS_AUTHKEY && export TS_AUTHKEY
#   TS_HOSTNAME        Tailscale machine name (default: gmh-mac).
#   PROVISION_XCODE_APP Xcode location (default /Applications/Xcode.app); tests point it elsewhere.
#
# Compatible with the bash 3.2 that ships with macOS.
set -euo pipefail

AVD_NAME="gmh_pixel_api35"
XCODE_APP="${PROVISION_XCODE_APP:-/Applications/Xcode.app}"
SYSTEM_IMAGE="system-images;android-35;google_apis;arm64-v8a"
TS_NAME="${TS_HOSTNAME:-gmh-mac}"
DRY="${PROVISION_DRY_RUN:-0}"
FAILED_OPTIONAL=""
DOCTOR_EXIT="not run"
KEYFILE=""

log() { printf '%s %s\n' "$(date '+%H:%M:%S')" "$*"; }
plan() { printf '[plan] %s\n' "$*"; }
die() { printf 'provision: %s\n' "$*" >&2; exit 1; }
is_set() { if [ -n "${1:-}" ]; then echo set; else echo "not set"; fi; }
is_https() { case "${1:-}" in https://*) return 0 ;; *) return 1 ;; esac; }
optional_failed() { FAILED_OPTIONAL="$FAILED_OPTIONAL $1"; log "WARNING: $1 failed; continuing"; }
sha256_of() { shasum -a 256 "$1" | cut -d' ' -f1; }
lower() { printf '%s' "$1" | tr 'A-F' 'a-f'; }

# The Tailscale key file is removed on any exit, including Ctrl-C or a killed session.
cleanup() { if [ -n "$KEYFILE" ]; then rm -f "$KEYFILE"; KEYFILE=""; fi; }
install_traps() {
	trap cleanup EXIT
	trap 'cleanup; exit 130' INT
	trap 'cleanup; exit 143' TERM
}

# Release tag to install: "latest" or vX.Y.Z[-suffix]; a bare X.Y.Z gets its "v".
gmh_version() {
	local v="${VERSION:-latest}"
	case "$v" in latest | v*) ;; *) v="v$v" ;; esac
	printf '%s' "$v"
}

guard_os() {
	if [ "$(uname -s)" != "Darwin" ]; then
		die "this script provisions macOS hosts only (uname: $(uname -s))"
	fi
	if [ "$DRY" != "1" ] && [ "$(id -u)" = "0" ]; then
		die "run as the regular user (ec2-user), not root; the script uses sudo where needed"
	fi
}

step_disk() {
	if [ "$DRY" = "1" ]; then plan "disk: grow the APFS root volume to the EBS size (ec2-macos-utils, if present)"; return; fi
	if command -v ec2-macos-utils >/dev/null 2>&1; then
		log "disk: growing the root volume"
		sudo ec2-macos-utils grow --id root || optional_failed "disk grow"
	else
		log "disk: ec2-macos-utils not found; skipping"
	fi
}

load_brew() {
	if [ -x /opt/homebrew/bin/brew ]; then eval "$(/opt/homebrew/bin/brew shellenv)"; fi
	command -v brew >/dev/null 2>&1
}

step_homebrew() {
	if [ "$DRY" = "1" ]; then
		plan "homebrew: install node ffmpeg openjdk@17 tailscale and the android-commandlinetools cask"
		plan "npm: install -g agent-device expo-device-hub"
		return
	fi
	load_brew || die "Homebrew not found; the EC2 macOS AMIs ship it at /opt/homebrew"
	log "homebrew: installing packages"
	brew install node ffmpeg openjdk@17 tailscale || die "brew install failed"
	brew install --cask android-commandlinetools || die "android-commandlinetools install failed"
	log "npm: installing agent-device and expo-device-hub"
	npm install -g agent-device expo-device-hub || die "npm install failed"
}

step_android() {
	if [ "$DRY" = "1" ]; then
		plan "android sdk: platform-tools, emulator, $SYSTEM_IMAGE; accept licenses"
		plan "android sdk: create AVD $AVD_NAME if missing"
		return
	fi
	load_brew || die "Homebrew not found"
	JAVA_HOME="$(brew --prefix openjdk@17)/libexec/openjdk.jdk/Contents/Home"
	ANDROID_HOME="$(brew --prefix)/share/android-commandlinetools"
	export JAVA_HOME ANDROID_HOME
	export PATH="$ANDROID_HOME/platform-tools:$ANDROID_HOME/emulator:$PATH"
	log "android sdk: root $ANDROID_HOME"
	# `yes` dies of SIGPIPE once sdkmanager exits; only sdkmanager's own status counts.
	(set +o pipefail; yes | sdkmanager --sdk_root="$ANDROID_HOME" --licenses >/dev/null) ||
		die "Android SDK licenses were not accepted"
	sdkmanager --sdk_root="$ANDROID_HOME" "platform-tools" "emulator" "$SYSTEM_IMAGE" || die "sdkmanager failed"
	if avdmanager list avd 2>/dev/null | grep -q "Name: $AVD_NAME\$"; then
		log "android sdk: AVD $AVD_NAME already exists"
	else
		echo no | avdmanager create avd -n "$AVD_NAME" -k "$SYSTEM_IMAGE" -d pixel_7 || die "avdmanager create failed"
	fi
	if ! grep -q "ANDROID_HOME" "$HOME/.zprofile" 2>/dev/null; then
		# shellcheck disable=SC2016 # $ANDROID_HOME and $PATH must stay literal in .zprofile
		{
			echo "export JAVA_HOME=\"$JAVA_HOME\""
			echo "export ANDROID_HOME=\"$ANDROID_HOME\""
			echo 'export PATH="$ANDROID_HOME/platform-tools:$ANDROID_HOME/emulator:$PATH"'
		} >>"$HOME/.zprofile"
	fi
}

step_xcode() {
	local manual="manual: brew install xcodes && xcodes install --latest (asks for an Apple ID), then re-run this script"
	if [ -d "$XCODE_APP" ]; then
		if [ "$DRY" = "1" ]; then plan "xcode: present; accept license, first launch, download the iOS platform"; return; fi
	elif [ -z "${XCODE_XIP_URL:-}" ]; then
		if [ "$DRY" = "1" ]; then plan "xcode: skipped (XCODE_XIP_URL not set and Xcode missing) -> $manual"; return; fi
		log "xcode: skipped (XCODE_XIP_URL not set and Xcode missing) -> $manual"
		optional_failed "xcode"
		return
	else
		if [ "$DRY" = "1" ]; then
			plan "xcode: download the .xip from XCODE_XIP_URL (checksum $(is_set "${XCODE_XIP_SHA256:-}")), expand, move to /Applications"
			plan "xcode: accept license, first launch, download the iOS platform"
			return
		fi
		# The cache file is keyed by the checksum, or without one by the URL minus its query
		# (a new presigned URL for the same object keeps the key), so a partial download only
		# resumes into the same source. Caches for any other source are dropped to save disk.
		local dir="$HOME/.cache/gmh-xcode" sha key xip old
		sha=$(lower "${XCODE_XIP_SHA256:-}")
		key="$sha"
		[ -n "$key" ] || key=$(printf '%s' "${XCODE_XIP_URL%%\?*}" | shasum -a 256 | cut -c1-12)
		xip="$dir/Xcode-$key.xip"
		mkdir -p "$dir" || { optional_failed "xcode cache dir"; return; }
		for old in "$dir"/*.xip; do
			if [ -e "$old" ] && [ "$old" != "$xip" ]; then rm -f "$old"; fi
		done
		if [ -n "$sha" ] && [ -f "$xip" ] && [ "$(sha256_of "$xip" || true)" = "$sha" ]; then
			log "xcode: the cached .xip matches its checksum; skipping the download"
		else
			log "xcode: downloading the .xip (this takes a while; re-runs resume it)"
			if ! curl -fsSL --retry 5 --retry-all-errors -C - -o "$xip" "$XCODE_XIP_URL"; then
				optional_failed "xcode download (re-run to resume; presign a new URL if it expired)"; return
			fi
			if [ -n "$sha" ] && [ "$(sha256_of "$xip" || true)" != "$sha" ]; then
				rm -f "$xip"; optional_failed "xcode checksum"; return
			fi
		fi
		log "xcode: expanding"
		rm -rf "$dir"/Xcode*.app
		# An unverified .xip that does not expand may be corrupt (resumed onto a replaced
		# object): drop it so a re-run downloads it again. A checksum-verified one is intact,
		# so the cause is local (usually disk space) and it is kept.
		if ! (cd "$dir" && xip --expand "$(basename "$xip")"); then
			if [ -n "$sha" ]; then
				optional_failed "xcode expand (verified download kept; check free disk space, then re-run)"
			else
				rm -f "$xip"; optional_failed "xcode expand (unverified download removed; re-run)"
			fi
			return
		fi
		local app
		app=$(find "$dir" -maxdepth 1 -name 'Xcode*.app' | head -n 1 || true)
		[ -n "$app" ] || { rm -f "$xip"; optional_failed "xcode expand (archive has no Xcode app; check XCODE_XIP_URL)"; return; }
		sudo mv "$app" "$XCODE_APP" || { optional_failed "xcode move"; return; }
		rm -rf "$dir"
	fi
	log "xcode: configuring"
	sudo xcode-select -s "$XCODE_APP/Contents/Developer" || { optional_failed "xcode-select"; return; }
	sudo xcodebuild -license accept || { optional_failed "xcode license"; return; }
	sudo xcodebuild -runFirstLaunch || { optional_failed "xcode first launch"; return; }
	log "xcode: downloading the iOS simulator runtime (several GB)"
	xcodebuild -downloadPlatform iOS || optional_failed "iOS platform download"
}

step_gmh() {
	if [ "$DRY" = "1" ]; then
		if [ -n "${GMH_BINARY_URL:-}" ]; then
			plan "gentle-mobile-hub: install from GMH_BINARY_URL into ~/.local/bin"
		else
			plan "gentle-mobile-hub: install $(gmh_version) with the release install.sh into ~/.local/bin"
		fi
		plan "gentle-mobile-hub: doctor"
		return
	fi
	mkdir -p "$HOME/.local/bin"
	export PATH="$HOME/.local/bin:$PATH"
	if [ -n "${GMH_BINARY_URL:-}" ]; then
		log "gentle-mobile-hub: installing from GMH_BINARY_URL"
		curl -fsSL --retry 3 -o "$HOME/.local/bin/.gentle-mobile-hub.tmp" "$GMH_BINARY_URL" || die "binary download failed"
		if [ "$(sha256_of "$HOME/.local/bin/.gentle-mobile-hub.tmp" || true)" != "$(lower "$GMH_BINARY_SHA256")" ]; then
			rm -f "$HOME/.local/bin/.gentle-mobile-hub.tmp"; die "GMH_BINARY_URL checksum mismatch"
		fi
		chmod 0755 "$HOME/.local/bin/.gentle-mobile-hub.tmp"
		"$HOME/.local/bin/.gentle-mobile-hub.tmp" version || die "downloaded binary does not run"
		mv -f "$HOME/.local/bin/.gentle-mobile-hub.tmp" "$HOME/.local/bin/gentle-mobile-hub"
	else
		local version url tmp
		version=$(gmh_version)
		if [ "$version" = "latest" ]; then
			url="https://github.com/JunDavd/gentle-mobile-hub/releases/latest/download/install.sh"
		else
			url="https://github.com/JunDavd/gentle-mobile-hub/releases/download/$version/install.sh"
		fi
		log "gentle-mobile-hub: installing $version (install.sh verifies the binary against SHA256SUMS)"
		tmp=$(mktemp) || die "mktemp failed"
		curl -fsSL --retry 3 -o "$tmp" "$url" || { rm -f "$tmp"; die "install.sh download failed"; }
		VERSION="$version" INSTALL_DIR="$HOME/.local/bin" sh "$tmp" || { rm -f "$tmp"; die "gentle-mobile-hub install failed"; }
		rm -f "$tmp"
	fi
	# shellcheck disable=SC2016 # literal in .zprofile
	grep -q '.local/bin' "$HOME/.zprofile" 2>/dev/null || echo 'export PATH="$HOME/.local/bin:$PATH"' >>"$HOME/.zprofile"
	log "gentle-mobile-hub: doctor"
	set +e
	gentle-mobile-hub doctor
	DOCTOR_EXIT=$?
	set -e
}

step_tailscale() {
	if [ "$DRY" = "1" ]; then
		plan "tailscale: start the daemon (brew services)"
		if [ -n "${TS_AUTHKEY:-}" ]; then
			plan "tailscale: up with auth key as $TS_NAME"
		else
			plan "tailscale: no TS_AUTHKEY -> run: sudo tailscale up --hostname=$TS_NAME (opens a login URL)"
		fi
		return
	fi
	load_brew || die "Homebrew not found"
	sudo brew services start tailscale || { optional_failed "tailscaled start"; return; }
	if [ -n "${TS_AUTHKEY:-}" ]; then
		log "tailscale: up as $TS_NAME (auth key set)"
		# umask keeps the file private from the moment it exists; the traps remove it on any exit.
		KEYFILE=$( (umask 077; mktemp) ) || { optional_failed "tailscale up (temporary key file)"; return; }
		if printf '%s' "$TS_AUTHKEY" >"$KEYFILE"; then
			sudo tailscale up --auth-key="file:$KEYFILE" --hostname="$TS_NAME" >/dev/null || optional_failed "tailscale up"
		else
			optional_failed "tailscale up (temporary key file)"
		fi
		cleanup
	else
		log "tailscale: run 'sudo tailscale up --hostname=$TS_NAME' and open the login URL it prints"
	fi
}

# Prints the first line of a tool's version output, "installed (version unknown)" when the
# tool exists but prints nothing, or "missing".
tool_version() {
	command -v "$1" >/dev/null 2>&1 || { echo missing; return; }
	local out rc=0
	out=$("$@" 2>/dev/null) || rc=$?
	# A non-zero exit means the tool is present but unusable, such as the xcodebuild
	# shim of the Command Line Tools when Xcode itself is missing.
	if [ "$rc" -ne 0 ]; then echo "not working (exit $rc)"; return; fi
	out=$(printf '%s\n' "$out" | head -n 1 || true)
	echo "${out:-installed (version unknown)}"
}

ios_runtimes() {
	local r
	r=$(xcrun simctl list runtimes 2>/dev/null | sed -n 's/^\(iOS [0-9.]*\).*/\1/p' | paste -sd, - || true)
	echo "${r:-none}"
}

step_summary() {
	if [ "$DRY" = "1" ]; then plan "summary: versions, doctor result, Tailscale name and the serve command"; return; fi
	local ts_dns="" ts_ip=""
	if command -v tailscale >/dev/null 2>&1; then
		ts_dns=$(tailscale status --json 2>/dev/null | sed -n 's/.*"DNSName": *"\([^"]*\)\.".*/\1/p' | head -n 1 || true)
		ts_ip=$(tailscale ip -4 2>/dev/null | head -n 1 || true)
	fi
	[ -n "$ts_dns" ] || ts_dns="<tailscale-name>"
	echo
	log "summary"
	echo "  Xcode:              $(tool_version xcodebuild -version)"
	echo "  iOS runtimes:       $(ios_runtimes)"
	echo "  Android emulator:   $(tool_version emulator -version)"
	echo "  node:               $(tool_version node --version)"
	echo "  agent-device:       $(tool_version agent-device --version)"
	echo "  expo-device-hub:    $(tool_version expo-device-hub --version)"
	echo "  gentle-mobile-hub:  $(tool_version gentle-mobile-hub version)"
	echo "  doctor exit code:   $DOCTOR_EXIT"
	echo "  optional failures: ${FAILED_OPTIONAL:- none}"
	echo
	if [ -z "$ts_ip" ]; then
		echo "Tailscale has no address yet: run 'sudo tailscale up --hostname=$TS_NAME', then re-run this script for the serve command."
		return
	fi
	echo "Open a new login shell (exec zsh -l) so PATH includes ~/.local/bin and the Android SDK."
	echo "Start the hub after loading GENTLE_MOBILE_TOKEN from your secret store (never write it to a file):"
	echo "  gentle-mobile-hub serve --addr $ts_ip:8787 --public-host $ts_dns"
	echo "Binding to the Tailscale address keeps the hub off every other interface."
	echo "Then, on your machine: /mobile setup http://$ts_dns:8787"
}

validate_inputs() {
	if [ -n "${XCODE_XIP_URL:-}" ] && ! is_https "$XCODE_XIP_URL"; then die "XCODE_XIP_URL must be an https URL"; fi
	if [ -n "${XCODE_XIP_URL:-}" ] && [ -z "${XCODE_XIP_SHA256:-}" ]; then
		log "WARNING: XCODE_XIP_SHA256 not set; only Apple's xip signature check protects the download"
	fi
	# VERSION is only used without GMH_BINARY_URL; an unrelated exported VERSION must not block it.
	local re='^(latest|v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?)$'
	if [ -z "${GMH_BINARY_URL:-}" ] && ! [[ "${VERSION:-latest}" =~ $re ]]; then
		die "VERSION must be latest or a release like v0.2.0"
	fi
	if [ -n "${GMH_BINARY_URL:-}" ]; then
		is_https "$GMH_BINARY_URL" || die "GMH_BINARY_URL must be an https URL"
		[ -n "${GMH_BINARY_SHA256:-}" ] || die "GMH_BINARY_SHA256 is required with GMH_BINARY_URL"
	fi
}

main() {
	guard_os
	validate_inputs
	install_traps
	log "provisioning (dry run: $DRY; Xcode URL $(is_set "${XCODE_XIP_URL:-}"), Tailscale key $(is_set "${TS_AUTHKEY:-}"), binary URL $(is_set "${GMH_BINARY_URL:-}"))"
	step_disk
	step_xcode
	step_homebrew
	step_android
	step_gmh
	step_tailscale
	step_summary
}

# Sourcing the file (tests) defines the functions without running anything. Run as a file
# BASH_SOURCE[0] is $0; piped through stdin (bash -s < file) it is empty: both run main.
if [ -z "${BASH_SOURCE[0]:-}" ] || [ "${BASH_SOURCE[0]}" = "$0" ]; then
	main "$@"
fi
