#!/usr/bin/env bash
# Offline tests for scripts/provision-macos.sh (dry run only). Run with: bash scripts/test/test-provision.sh
set -euo pipefail

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
SCRIPT="$ROOT/scripts/provision-macos.sh"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT INT TERM

pass=0
fail=0
ok() { pass=$((pass + 1)); printf 'ok   %s\n' "$1"; }
ko() { fail=$((fail + 1)); printf 'FAIL %s\n' "$1"; }

# Stub installers: any call is recorded, so the dry run must leave the log empty.
STUBS="$WORK/stubs"
CALLS="$WORK/calls.log"
mkdir -p "$STUBS"
: >"$CALLS"
for cmd in brew npm sdkmanager avdmanager curl xip tailscale sudo xcodebuild xcode-select ec2-macos-utils gentle-mobile-hub; do
	printf '#!/bin/sh\necho "%s $*" >>"%s"\nexit 0\n' "$cmd" "$CALLS" >"$STUBS/$cmd"
	chmod +x "$STUBS/$cmd"
done

run() { # extra env assignments as args
	# A missing Xcode path keeps the plan independent of the host (a Mac may have Xcode installed).
	env PATH="$STUBS:$PATH" HOME="$WORK/home" PROVISION_XCODE_APP="$WORK/no-Xcode.app" "$@" bash "$SCRIPT" >"$WORK/out" 2>"$WORK/err"
}

# 1. non-macOS without override
if run PROVISION_DRY_RUN=1; then
	if [ "$(uname -s)" = "Darwin" ]; then ok "runs on macOS (guard not applicable)"; else ko "non-macOS must be refused"; fi
else
	if grep -qi "macOS" "$WORK/err"; then ok "refuses non-macOS without the test override"; else ko "non-macOS message: $(cat "$WORK/err")"; fi
fi

# 2. plain dry run
if run PROVISION_DRY_RUN=1 PROVISION_ALLOW_NON_MACOS=1; then
	ok "dry run exits 0"
	for pat in "disk" "homebrew" "gmh_pixel_api35" "xcode: skipped" "xcodes install --latest" "gentle-mobile-hub: install" "doctor" "tailscale up" "summary"; do
		if grep -qi -- "$pat" "$WORK/out"; then ok "plan mentions: $pat"; else ko "plan missing: $pat"; fi
	done
else
	ko "dry run failed: $(cat "$WORK/err")"
fi

# 3. sensitive values never printed
if run PROVISION_DRY_RUN=1 PROVISION_ALLOW_NON_MACOS=1 TS_AUTHKEY=tskey-SECRET123 \
	XCODE_XIP_URL='https://x.example/y?X-Amz-Signature=SIG456' GMH_BINARY_URL='https://z.example/b?sig=SIG789'; then
	if grep -qi "xcode: download" "$WORK/out" && grep -qi "tailscale: up with auth key" "$WORK/out" && grep -qi "gentle-mobile-hub: install from GMH_BINARY_URL" "$WORK/out"; then
		ok "plans the URL and auth-key paths"
	else
		ko "url/authkey plan lines: $(grep -i 'xcode\|tailscale\|gentle-mobile-hub' "$WORK/out" | tr '\n' '|')"
	fi
	if grep -q "SECRET123\|SIG456\|SIG789" "$WORK/out" "$WORK/err"; then ko "printed a sensitive value"; else ok "never prints auth keys or presigned URLs"; fi
else
	ko "dry run with sensitive env failed: $(cat "$WORK/err")"
fi

# 4. no installer was executed by any dry run
if [ -s "$CALLS" ]; then ko "dry run executed: $(tr '\n' '|' <"$CALLS")"; else ok "dry run executes no installer"; fi

# 5. syntax and lint
if bash -n "$SCRIPT"; then ok "bash -n"; else ko "bash -n"; fi
if command -v shellcheck >/dev/null 2>&1; then
	if shellcheck -s bash "$SCRIPT"; then ok "shellcheck"; else ko "shellcheck"; fi
else
	printf 'skip shellcheck (not installed)\n'
fi

printf '%s passed, %s failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
