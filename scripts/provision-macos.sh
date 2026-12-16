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
#   TS_AUTHKEY         Tailscale auth key for a non-interactive `tailscale up`.
#   TS_HOSTNAME        Tailscale machine name (default: gmh-mac).
#   PROVISION_ALLOW_NON_MACOS=1  Test-only: allow the dry run on Linux.
#   PROVISION_XCODE_APP          Xcode location (default /Applications/Xcode.app); tests point it elsewhere.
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

log() { printf '%s %s\n' "$(date '+%H:%M:%S')" "$*"; }
plan() { printf '[plan] %s\n' "$*"; }
die() { printf 'provision: %s\n' "$*" >&2; exit 1; }
is_set() { if [ -n "${1:-}" ]; then echo set; else echo "not set"; fi; }
optional_failed() { FAILED_OPTIONAL="$FAILED_OPTIONAL $1"; log "WARNING: $1 failed; continuing"; }

guard_os() {
	if [ "$(uname -s)" != "Darwin" ] && [ "${PROVISION_ALLOW_NON_MACOS:-0}" != "1" ]; then
		die "this script provisions macOS hosts only (uname: $(uname -s))"
	fi
	if [ "$(id -u)" = "0" ]; then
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
	yes | sdkmanager --sdk_root="$ANDROID_HOME" --licenses >/dev/null || true
	sdkmanager --sdk_root="$ANDROID_HOME" "platform-tools" "emulator" "$SYSTEM_IMAGE" || die "sdkmanager failed"
	if avdmanager list avd 2>/dev/null | grep -q "Name: $AVD_NAME\$"; then
		log "android sdk: AVD $AVD_NAME already exists"
	else
		echo no | avdmanager create avd -n "$AVD_NAME" -k "$SYSTEM_IMAGE" -d pixel_7 || die "avdmanager create failed"
	fi
	if ! grep -q "ANDROID_HOME" "$HOME/.zprofile" 2>/dev/null; then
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
		local dir
		dir=$(mktemp -d)
		log "xcode: downloading the .xip (this takes a while)"
		if ! curl -fsSL -o "$dir/Xcode.xip" "$XCODE_XIP_URL"; then
			rm -rf "$dir"; optional_failed "xcode download"; return
		fi
		if [ -n "${XCODE_XIP_SHA256:-}" ]; then
			local got
			got=$(shasum -a 256 "$dir/Xcode.xip" | cut -d' ' -f1)
			if [ "$got" != "$(printf '%s' "$XCODE_XIP_SHA256" | tr 'A-F' 'a-f')" ]; then
				rm -rf "$dir"; optional_failed "xcode checksum"; return
			fi
		fi
		log "xcode: expanding"
		(cd "$dir" && xip --expand Xcode.xip) || { rm -rf "$dir"; optional_failed "xcode expand"; return; }
		local app
		app=$(find "$dir" -maxdepth 1 -name 'Xcode*.app' | head -n 1)
		[ -n "$app" ] || { rm -rf "$dir"; optional_failed "xcode expand (no .app)"; return; }
		sudo mv "$app" "$XCODE_APP" || { rm -rf "$dir"; optional_failed "xcode move"; return; }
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
			plan "gentle-mobile-hub: install ${VERSION:-latest} with the release install.sh into ~/.local/bin"
		fi
		plan "gentle-mobile-hub: doctor"
		return
	fi
	mkdir -p "$HOME/.local/bin"
	export PATH="$HOME/.local/bin:$PATH"
	if [ -n "${GMH_BINARY_URL:-}" ]; then
		log "gentle-mobile-hub: installing from GMH_BINARY_URL"
		curl -fsSL -o "$HOME/.local/bin/.gentle-mobile-hub.tmp" "$GMH_BINARY_URL" || die "binary download failed"
		chmod 0755 "$HOME/.local/bin/.gentle-mobile-hub.tmp"
		"$HOME/.local/bin/.gentle-mobile-hub.tmp" version || die "downloaded binary does not run"
		mv -f "$HOME/.local/bin/.gentle-mobile-hub.tmp" "$HOME/.local/bin/gentle-mobile-hub"
	else
		log "gentle-mobile-hub: installing ${VERSION:-latest}"
		curl -fsSL https://github.com/JunDavd/gentle-mobile-hub/releases/latest/download/install.sh |
			VERSION="${VERSION:-latest}" INSTALL_DIR="$HOME/.local/bin" sh || die "gentle-mobile-hub install failed"
	fi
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
		sudo tailscale up --authkey="$TS_AUTHKEY" --hostname="$TS_NAME" >/dev/null || optional_failed "tailscale up"
	else
		log "tailscale: run 'sudo tailscale up --hostname=$TS_NAME' and open the login URL it prints"
	fi
}

step_summary() {
	if [ "$DRY" = "1" ]; then plan "summary: versions, doctor result, Tailscale name and the serve command"; return; fi
	local ts_dns="<tailscale-name>"
	if command -v tailscale >/dev/null 2>&1; then
		ts_dns=$(tailscale status --json 2>/dev/null | sed -n 's/.*"DNSName": *"\([^"]*\)\.".*/\1/p' | head -n 1)
		[ -n "$ts_dns" ] || ts_dns="<tailscale-name>"
	fi
	echo
	log "summary"
	echo "  Xcode:              $(xcodebuild -version 2>/dev/null | head -n 1 || echo missing)"
	echo "  iOS runtimes:       $(xcrun simctl list runtimes 2>/dev/null | grep -c iOS || true)"
	echo "  Android emulator:   $(emulator -version 2>/dev/null | head -n 1 || echo missing)"
	echo "  node:               $(node --version 2>/dev/null || echo missing)"
	echo "  agent-device:       $(command -v agent-device >/dev/null && echo installed || echo missing)"
	echo "  expo-device-hub:    $(command -v expo-device-hub >/dev/null && echo installed || echo missing)"
	echo "  gentle-mobile-hub:  $(gentle-mobile-hub version 2>/dev/null || echo missing)"
	echo "  doctor exit code:   $DOCTOR_EXIT"
	echo "  optional failures: ${FAILED_OPTIONAL:- none}"
	echo
	echo "Start the hub after loading GENTLE_MOBILE_TOKEN from your secret store (never write it to a file):"
	echo "  gentle-mobile-hub serve --addr 0.0.0.0:8787 --public-host $ts_dns"
	echo "Then, on your machine: /mobile setup http://$ts_dns:8787"
}

main() {
	guard_os
	log "provisioning (dry run: $DRY; Xcode URL $(is_set "${XCODE_XIP_URL:-}"), Tailscale key $(is_set "${TS_AUTHKEY:-}"), binary URL $(is_set "${GMH_BINARY_URL:-}"))"
	step_disk
	step_homebrew
	step_android
	step_xcode
	step_gmh
	step_tailscale
	step_summary
}

main "$@"
