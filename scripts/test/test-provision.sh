#!/usr/bin/env bash
# Offline tests for scripts/provision-macos.sh. Run with: bash scripts/test/test-provision.sh
# A stubbed `uname` reports Darwin, so the script runs as on a Mac without touching the host:
# every installer, downloader and sudo is a stub on PATH, and HOME and the temp dir live in a
# mktemp directory outside the repository.
set -euo pipefail

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
SCRIPT="$ROOT/scripts/provision-macos.sh"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT INT TERM

pass=0
fail=0
ok() { pass=$((pass + 1)); printf 'ok   %s\n' "$1"; }
ko() { fail=$((fail + 1)); printf 'FAIL %s\n' "$1"; }

STUBS="$WORK/stubs"
CALLS="$WORK/calls.log"
SCRATCH="$WORK/scratch"
mkdir -p "$STUBS" "$SCRATCH"
: >"$CALLS"

# Installers record their arguments.
for cmd in brew npm sdkmanager avdmanager xip xcodebuild xcode-select ec2-macos-utils gentle-mobile-hub; do
	printf '#!/bin/sh\necho "%s $*" >>"%s"\nexit 0\n' "$cmd" "$CALLS" >"$STUBS/$cmd"
done
cat >"$STUBS/uname" <<'EOF'
#!/bin/sh
echo "${FAKE_UNAME:-Darwin}"
EOF
# sudo snapshots the temp dir during `tailscale up`, then fails it (SUDO_MODE=fail) or
# interrupts its caller (SUDO_MODE=interrupt).
cat >"$STUBS/sudo" <<EOF
#!/bin/sh
echo "sudo \$*" >>"$CALLS"
case "\$*" in
*"tailscale up"*)
	ls "$SCRATCH" >"$WORK/keyfiles-during-up"
	[ "\${SUDO_MODE:-}" = fail ] && exit 1
	[ "\${SUDO_MODE:-}" = interrupt ] && kill -TERM "\$PPID"
	;;
esac
exit 0
EOF
# curl copies CURL_BODY to the -o path.
cat >"$STUBS/curl" <<EOF
#!/bin/sh
echo "curl \$*" >>"$CALLS"
out=""
while [ \$# -gt 0 ]; do
	if [ "\$1" = "-o" ]; then out="\$2"; shift; fi
	shift
done
[ -n "\$out" ] && [ -n "\${CURL_BODY:-}" ] && cp "\$CURL_BODY" "\$out"
exit 0
EOF
# tailscale is down: every subcommand fails, as when the daemon is not running.
printf '#!/bin/sh\nexit 1\n' >"$STUBS/tailscale"
printf '#!/bin/sh\necho 1.4.0\n' >"$STUBS/agent-device"
chmod +x "$STUBS"/*

run() { # dry runs; extra env assignments as args
	env PATH="$STUBS:$PATH" HOME="$WORK/home" TMPDIR="$SCRATCH" PROVISION_XCODE_APP="$WORK/no-Xcode.app" \
		"$@" bash "$SCRIPT" >"$WORK/out" 2>"$WORK/err"
}

# Sources the script in a subshell and runs one snippet with its functions (real mode).
unit() { # env assignments..., then the snippet as the last argument
	local snippet="${*: -1}"
	local -a assigns=("${@:1:$#-1}")
	rm -rf "$WORK/home" && mkdir -p "$WORK/home"
	env PATH="$STUBS:$PATH" HOME="$WORK/home" TMPDIR="$SCRATCH" PROVISION_XCODE_APP="$WORK/no-Xcode.app" \
		${assigns[@]+"${assigns[@]}"} bash -c ". \"$SCRIPT\"; $snippet" >"$WORK/out" 2>"$WORK/err"
}

# 1. refuses non-macOS hosts
if run FAKE_UNAME=Linux PROVISION_DRY_RUN=1; then ko "non-macOS must be refused"; else
	if grep -q "macOS hosts only" "$WORK/err"; then ok "refuses non-macOS hosts"; else ko "non-macOS message: $(cat "$WORK/err")"; fi
fi

# 2. plain dry run on (simulated) macOS
if run PROVISION_DRY_RUN=1; then
	ok "dry run exits 0"
	for pat in "disk" "homebrew" "gmh_pixel_api35" "xcode: skipped" "xcodes install --latest" "gentle-mobile-hub: install latest" "doctor" "tailscale up" "summary"; do
		if grep -qi -- "$pat" "$WORK/out"; then ok "plan mentions: $pat"; else ko "plan missing: $pat"; fi
	done
else
	ko "dry run failed: $(cat "$WORK/err")"
fi

# 3. sensitive values never printed
if run PROVISION_DRY_RUN=1 TS_AUTHKEY=tskey-SECRET123 \
	XCODE_XIP_URL='https://x.example/y?X-Amz-Signature=SIG456' GMH_BINARY_URL='https://z.example/b?sig=SIG789' GMH_BINARY_SHA256=abc; then
	if grep -qi "xcode: download" "$WORK/out" && grep -qi "tailscale: up with auth key" "$WORK/out" && grep -qi "gentle-mobile-hub: install from GMH_BINARY_URL" "$WORK/out"; then
		ok "plans the URL and auth-key paths"
	else
		ko "url/authkey plan lines: $(grep -i 'xcode\|tailscale\|gentle-mobile-hub' "$WORK/out" | tr '\n' '|')"
	fi
	if grep -q "SECRET123\|SIG456\|SIG789" "$WORK/out" "$WORK/err"; then ko "printed a sensitive value"; else ok "never prints auth keys or presigned URLs"; fi
else
	ko "dry run with sensitive env failed: $(cat "$WORK/err")"
fi

# 4. unsafe inputs are refused before anything runs
if run PROVISION_DRY_RUN=1 GMH_BINARY_URL='https://z.example/b?sig=SIG789'; then ko "binary URL without checksum must be refused"; else
	if grep -q "GMH_BINARY_SHA256 is required" "$WORK/err" && ! grep -q SIG789 "$WORK/err"; then ok "requires a checksum for GMH_BINARY_URL"; else ko "checksum message"; fi
fi
if run PROVISION_DRY_RUN=1 XCODE_XIP_URL='http://x.example/Xcode.xip'; then ko "http Xcode URL must be refused"; else
	if grep -q "must be an https URL" "$WORK/err"; then ok "refuses a non-https Xcode URL"; else ko "https message"; fi
fi
if run PROVISION_DRY_RUN=1 XCODE_XIP_URL='https://x.example/Xcode.xip'; then
	if grep -q "XCODE_XIP_SHA256 not set" "$WORK/out"; then ok "warns when the Xcode checksum is missing"; else ko "missing checksum warning"; fi
else ko "Xcode URL without checksum should only warn"; fi
if run PROVISION_DRY_RUN=1 VERSION='invalid/path'; then ko "an invalid VERSION must be refused"; else
	if grep -q "VERSION must be latest or a release" "$WORK/err"; then ok "refuses an invalid VERSION"; else ko "VERSION message"; fi
fi

# 5. release version and Xcode state in the plan
if run PROVISION_DRY_RUN=1 VERSION=v0.2.0 && grep -q "install v0.2.0 " "$WORK/out"; then ok "honors an explicit release version"; else ko "explicit VERSION plan"; fi
if run PROVISION_DRY_RUN=1 VERSION=0.2.0 && grep -q "install v0.2.0 " "$WORK/out"; then ok "adds the v to a bare version"; else ko "bare VERSION plan"; fi
mkdir -p "$WORK/Xcode.app"
if run PROVISION_DRY_RUN=1 PROVISION_XCODE_APP="$WORK/Xcode.app" XCODE_XIP_URL='https://x.example/Xcode.xip' &&
	grep -q "xcode: present" "$WORK/out" && ! grep -q "xcode: download" "$WORK/out"; then
	ok "an installed Xcode skips the download"
else ko "installed Xcode plan"; fi

# 6. Xcode is planned before the slow Homebrew and Android steps
if run PROVISION_DRY_RUN=1; then
	x=$(grep -n "xcode:" "$WORK/out" | head -n 1 | cut -d: -f1); h=$(grep -n "homebrew:" "$WORK/out" | head -n 1 | cut -d: -f1)
	if [ -n "$x" ] && [ -n "$h" ] && [ "$x" -lt "$h" ]; then ok "plans Xcode before Homebrew"; else ko "step order"; fi
fi

# 7. no installer was executed by any dry run
if [ -s "$CALLS" ]; then ko "dry run executed: $(tr '\n' '|' <"$CALLS")"; else ok "dry run executes no installer"; fi

# 8. a binary with the wrong checksum is never run and keeps the previous install
printf '#!/bin/sh\ntouch "%s/ran"\n' "$WORK" >"$WORK/evil"
if unit CURL_BODY="$WORK/evil" GMH_BINARY_URL=https://z.example/b GMH_BINARY_SHA256=0000 \
	'mkdir -p "$HOME/.local/bin"; echo old >"$HOME/.local/bin/gentle-mobile-hub"; step_gmh'; then
	ko "checksum mismatch must fail"
elif grep -q "checksum mismatch" "$WORK/err" && [ ! -e "$WORK/ran" ] &&
	[ "$(cat "$WORK/home/.local/bin/gentle-mobile-hub")" = old ] && [ ! -e "$WORK/home/.local/bin/.gentle-mobile-hub.tmp" ]; then
	ok "a binary checksum mismatch runs nothing and keeps the previous install"
else ko "binary checksum mismatch: $(cat "$WORK/err")"; fi

# 9. an Xcode checksum mismatch is an optional failure and drops the bad download
printf 'not xcode' >"$WORK/badxip"
if unit CURL_BODY="$WORK/badxip" XCODE_XIP_URL=https://x.example/Xcode.xip XCODE_XIP_SHA256=ABCD \
	'step_xcode; echo "failed:$FAILED_OPTIONAL"'; then
	if grep -q "failed: xcode checksum" "$WORK/out" && [ ! -e "$WORK/home/.cache/gmh-xcode/Xcode-abcd.xip" ]; then
		ok "an Xcode checksum mismatch continues and deletes the download"
	else ko "xcode checksum handling: $(cat "$WORK/out")"; fi
else ko "xcode checksum mismatch must not abort: $(cat "$WORK/err")"; fi

# 10. the Tailscale key goes through a private file that never outlives the step
: >"$CALLS"
if unit SUDO_MODE=fail TS_AUTHKEY=tskey-SECRET123 'step_tailscale; echo "failed:$FAILED_OPTIONAL"'; then
	if grep -q "failed: tailscale up" "$WORK/out" && [ -s "$WORK/keyfiles-during-up" ] && [ -z "$(ls "$SCRATCH")" ] &&
		grep -q "auth-key=file:" "$CALLS" && ! grep -q SECRET123 "$CALLS" "$WORK/out" "$WORK/err"; then
		ok "a failed tailscale up keeps the key off argv and removes its file"
	else ko "tailscale key handling: $(tr '\n' '|' <"$CALLS")"; fi
else ko "a failed tailscale up must not abort: $(cat "$WORK/err")"; fi
rm -f "$WORK/keyfiles-during-up"
if unit SUDO_MODE=interrupt TS_AUTHKEY=tskey-SECRET123 'install_traps; step_tailscale'; then ko "an interrupted run must exit non-zero"; else
	if [ -s "$WORK/keyfiles-during-up" ] && [ -z "$(ls "$SCRATCH")" ]; then ok "an interrupted tailscale up removes the key file"; else ko "key file left after interrupt: $(ls "$SCRATCH")"; fi
fi

# 11. the summary survives a stopped Tailscale daemon and reports versions
if unit 'FAILED_OPTIONAL=" tailscaled start"; step_summary'; then
	if grep -q "agent-device: *1.4.0" "$WORK/out" && grep -q "expo-device-hub: *missing" "$WORK/out" &&
		grep -q "optional failures:  tailscaled start" "$WORK/out" && grep -q "Tailscale has no address yet" "$WORK/out" &&
		! grep -q "0.0.0.0" "$WORK/out"; then
		ok "the summary reports versions and failures with Tailscale down"
	else ko "summary content: $(cat "$WORK/out")"; fi
else ko "summary aborted with Tailscale down: $(cat "$WORK/err")"; fi

# 12. syntax and lint
if bash -n "$SCRIPT"; then ok "bash -n"; else ko "bash -n"; fi
if command -v shellcheck >/dev/null 2>&1; then
	if shellcheck -s bash --severity=warning "$SCRIPT"; then ok "shellcheck"; else ko "shellcheck"; fi
else
	printf 'skip shellcheck (not installed)\n'
fi

printf '%s passed, %s failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
