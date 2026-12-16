#!/bin/sh
# Offline tests for scripts/homebrew-formula.sh. Run with: sh scripts/test/test-formula.sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
GEN="$ROOT/scripts/homebrew-formula.sh"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT INT TERM

pass=0
fail=0
ok() { pass=$((pass + 1)); printf 'ok   %s\n' "$1"; }
ko() { fail=$((fail + 1)); printf 'FAIL %s\n' "$1"; }

SUMS="$WORK/SHA256SUMS"
i=1
for a in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
	printf '%064d  gentle-mobile-hub-%s\n' "$i" "$a" >>"$SUMS"
	i=$((i + 1))
done
printf '%064d  gentle-mobile-hub-windows-amd64.exe\n' 9 >>"$SUMS"

if sh "$GEN" v1.2.3 "$SUMS" >"$WORK/f.rb" 2>"$WORK/err"; then
	ok "generates a formula"
	grep -q 'class GentleMobileHub < Formula' "$WORK/f.rb" && ok "declares the formula class" || ko "class"
	grep -q 'version "1.2.3"' "$WORK/f.rb" && ok "strips the leading v from the version" || ko "version"
	i=1
	for a in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
		url="https://github.com/JunDavd/gentle-mobile-hub/releases/download/v1.2.3/gentle-mobile-hub-$a"
		sum=$(printf '%064d' "$i")
		if grep -q "url \"$url\"" "$WORK/f.rb" && grep -A1 "url \"$url\"" "$WORK/f.rb" | grep -q "sha256 \"$sum\""; then ok "$a url with its checksum"; else ko "$a url/checksum"; fi
		i=$((i + 1))
	done
	grep -q 'windows' "$WORK/f.rb" && ko "must not reference the windows asset" || ok "omits the windows asset"
	grep -q 'shell_output("#{bin}/gentle-mobile-hub version")' "$WORK/f.rb" && ok "test block runs version" || ko "test block"
else
	ko "generation failed"; cat "$WORK/err"
fi

grep -v linux-arm64 "$SUMS" >"$WORK/partial"
if sh "$GEN" 1.2.3 "$WORK/partial" >/dev/null 2>"$WORK/err"; then ko "missing checksum must fail"; else
	grep -q "gentle-mobile-hub-linux-arm64" "$WORK/err" && ok "fails naming the missing asset" || ko "missing asset message"
fi

if sh "$GEN" 2>/dev/null; then ko "usage error expected"; else ok "rejects missing arguments"; fi

for bad in 'v1.2.3#{system("id")}' '1.2' 'v1.2.3;rm' 'latest' '1.2.3-'; do
	if sh "$GEN" "$bad" "$SUMS" >/dev/null 2>"$WORK/err"; then ko "accepted invalid version $bad"; else
		grep -q "invalid version" "$WORK/err" && ok "rejects invalid version $bad" || ko "message for $bad"
	fi
done
sh "$GEN" v1.2.3-rc.1 "$SUMS" >/dev/null && ok "accepts a prerelease suffix" || ko "prerelease"

printf '%s passed, %s failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
