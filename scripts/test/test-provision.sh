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
[ -n "\$out" ] && [ -e "\$out" ] && echo "curl resumed-existing \$(basename "\$out")" >>"$CALLS"
[ -n "\$out" ] && [ -n "\${CURL_BODY:-}" ] && cp "\$CURL_BODY" "\$out"
exit 0
EOF
# tailscale is down: every subcommand fails, as when the daemon is not running.
printf '#!/bin/sh\necho "tailscale $*" >>"%s"\nexit 1\n' "$CALLS" >"$STUBS/tailscale"
cp "$STUBS/tailscale" "$WORK/tailscale-down"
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

# 12. stdin invocation (bash -s < script) still runs the provisioning
if env PATH="$STUBS:$PATH" HOME="$WORK/home" TMPDIR="$SCRATCH" PROVISION_DRY_RUN=1 bash -s <"$SCRIPT" >"$WORK/out" 2>"$WORK/err" &&
	grep -q "summary" "$WORK/out"; then ok "runs when piped through stdin"; else ko "stdin invocation: $(cat "$WORK/err")"; fi

# 13. VERSION is only validated when it is used
if run PROVISION_DRY_RUN=1 VERSION='unrelated/value' GMH_BINARY_URL=https://z.example/b GMH_BINARY_SHA256=abc; then
	ok "ignores VERSION when GMH_BINARY_URL is set"
else ko "VERSION must not block GMH_BINARY_URL: $(cat "$WORK/err")"; fi

# 14. Xcode downloads resume without a checksum, never mix sources, and drop stale caches
url='https://bucket.example/Xcode_26.xip'
key=$(printf '%s' "$url" | shasum -a 256 | cut -c1-12)
: >"$CALLS"
if unit XCODE_XIP_URL="$url?X-Amz-Signature=NEW" CURL_BODY="$WORK/badxip" \
	'mkdir -p "$HOME/.cache/gmh-xcode"; echo partial >"$HOME/.cache/gmh-xcode/Xcode-'"$key"'.xip"; echo stale >"$HOME/.cache/gmh-xcode/Xcode.xip"; step_xcode'; then
	if grep -q "curl resumed-existing Xcode-$key.xip" "$CALLS" && [ ! -e "$WORK/home/.cache/gmh-xcode/Xcode.xip" ]; then
		ok "resumes an unverified download of the same URL and drops stale caches"
	else ko "unverified resume: $(tr '\n' '|' <"$CALLS")"; fi
else ko "unverified resume aborted: $(cat "$WORK/err")"; fi
printf 'cached xcode' >"$WORK/goodxip"
sum=$(shasum -a 256 "$WORK/goodxip" | cut -d' ' -f1)
: >"$CALLS"
if unit XCODE_XIP_URL="$url" XCODE_XIP_SHA256="$sum" \
	'mkdir -p "$HOME/.cache/gmh-xcode"; cp "'"$WORK/goodxip"'" "$HOME/.cache/gmh-xcode/Xcode-'"$sum"'.xip"; step_xcode' &&
	grep -q "skipping the download" "$WORK/out" && ! grep -q "^curl" "$CALLS"; then
	ok "a cached .xip with the right checksum is not downloaded again"
else ko "checksum cache hit: $(tr '\n' '|' <"$CALLS")"; fi

# 14b. a .xip that does not expand (for example a resume onto a replaced object) is dropped
printf '#!/bin/sh\necho "xip $*" >>"%s"\nexit 1\n' "$CALLS" >"$STUBS/xip"
if unit XCODE_XIP_URL="$url" CURL_BODY="$WORK/badxip" 'step_xcode; echo "failed:$FAILED_OPTIONAL"' &&
	grep -q "failed: xcode expand" "$WORK/out" && [ -z "$(ls "$WORK/home/.cache/gmh-xcode" 2>/dev/null)" ]; then
	ok "a .xip that fails to expand is deleted so a re-run downloads it again"
else ko "failed expand cleanup: $(ls "$WORK/home/.cache/gmh-xcode" 2>/dev/null | tr '\n' ' ')"; fi
# 14c. a verified .xip that fails to expand (for example out of disk) is kept
printf 'verified xcode' >"$WORK/okxip"
okSum=$(shasum -a 256 "$WORK/okxip" | cut -d' ' -f1)
if unit XCODE_XIP_URL="$url" XCODE_XIP_SHA256="$okSum" CURL_BODY="$WORK/okxip" 'step_xcode; echo "failed:$FAILED_OPTIONAL"' &&
	grep -q "free disk space" "$WORK/out" && [ -e "$WORK/home/.cache/gmh-xcode/Xcode-$okSum.xip" ]; then
	ok "a verified .xip that fails to expand is kept"
else ko "verified expand failure: $(cat "$WORK/out")"; fi
printf '#!/bin/sh\necho "xip $*" >>"%s"\nexit 0\n' "$CALLS" >"$STUBS/xip"

# 14d. an archive with no Xcode app is dropped and named as the wrong archive
: >"$CALLS"
if unit XCODE_XIP_URL="$url" CURL_BODY="$WORK/badxip" 'step_xcode; echo "failed:$FAILED_OPTIONAL"' &&
	grep -q "^curl " "$CALLS" && grep -q "no Xcode app" "$WORK/out" && [ -z "$(ls "$WORK/home/.cache/gmh-xcode" 2>/dev/null)" ]; then
	ok "an archive without Xcode is deleted and reported as the wrong archive"
else ko "no-app handling: $(cat "$WORK/out")"; fi

# 15. summary: a tool that exists but fails is not reported as installed
printf '#!/bin/sh
echo "xcode-select: error: tool requires Xcode" >&2
exit 1
' >"$STUBS/xcodebuild"
if unit 'step_summary' && grep -q "Xcode: *not working (exit 1)" "$WORK/out"; then ok "reports a failing xcodebuild shim as not working"; else ko "xcodebuild shim: $(grep Xcode "$WORK/out")"; fi
printf '#!/bin/sh
echo "xcodebuild $*" >>"%s"
exit 0
' "$CALLS" >"$STUBS/xcodebuild"

# 16. summary with Tailscale up binds serve to the Tailscale address
printf '#!/bin/sh
case "$1" in ip) echo 100.64.0.7 ;; status) echo "{\\"DNSName\\": \\"gmh-mac.t.ts.net.\\"}" ;; esac
' >"$STUBS/tailscale"
if unit 'step_summary' && grep -q "serve --addr 100.64.0.7:8787 --public-host gmh-mac.t.ts.net" "$WORK/out"; then
	ok "binds serve to the Tailscale address"
else ko "serve command: $(grep -i serve "$WORK/out")"; fi
cp "$WORK/tailscale-down" "$STUBS/tailscale"

# 17. a non-zero doctor is recorded, not fatal
printf '#!/bin/sh
exit 0
' >"$WORK/install.sh"
printf '#!/bin/sh
[ "$1" = doctor ] && exit 3
exit 0
' >"$STUBS/gentle-mobile-hub"
if unit CURL_BODY="$WORK/install.sh" 'step_gmh; echo "doctor=$DOCTOR_EXIT"' && grep -q "doctor=3" "$WORK/out"; then
	ok "a non-zero doctor is recorded, not fatal"
else ko "doctor exit handling: $(cat "$WORK/err")"; fi
printf '#!/bin/sh
echo "gentle-mobile-hub $*" >>"%s"
exit 0
' "$CALLS" >"$STUBS/gentle-mobile-hub"

# 18. Android licenses: accepted without hanging on `yes`, and a refusal is fatal
if unit 'step_android'; then ok "accepts Android licenses (yes ends on SIGPIPE)"; else ko "license acceptance: $(cat "$WORK/err")"; fi
printf '#!/bin/sh
case "$*" in *--licenses*) head -n 1 >/dev/null; exit 1 ;; esac
exit 0
' >"$STUBS/sdkmanager"
if unit 'step_android'; then ko "a license refusal must exit non-zero"; elif grep -q "licenses were not accepted" "$WORK/err"; then
	ok "a license refusal is fatal"
else ko "license refusal message: $(cat "$WORK/err")"; fi
printf '#!/bin/sh
echo "sdkmanager $*" >>"%s"
exit 0
' "$CALLS" >"$STUBS/sdkmanager"
chmod +x "$STUBS"/*

# 19. syntax and lint
if bash -n "$SCRIPT"; then ok "bash -n"; else ko "bash -n"; fi
if command -v shellcheck >/dev/null 2>&1; then
	if shellcheck -s bash --severity=warning "$SCRIPT"; then ok "shellcheck"; else ko "shellcheck"; fi
else
	printf 'skip shellcheck (not installed)\n'
fi

printf '%s passed, %s failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
