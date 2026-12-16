#!/bin/sh
# Offline tests for scripts/install.sh. Run with: sh scripts/test/test-install.sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
INSTALL="$ROOT/scripts/install.sh"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT INT TERM

pass=0
fail=0
ok() { pass=$((pass + 1)); printf 'ok   %s\n' "$1"; }
ko() { fail=$((fail + 1)); printf 'FAIL %s\n' "$1"; }

case "$(uname -s)" in Darwin) OS=darwin ;; *) OS=linux ;; esac
case "$(uname -m)" in arm64 | aarch64) ARCH=arm64 ;; *) ARCH=amd64 ;; esac
ASSET="gentle-mobile-hub-$OS-$ARCH"

sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }

make_release() { # $1 dir
	mkdir -p "$1"
	printf '#!/bin/sh\necho "gentle-mobile-hub 9.9.9 %s/%s"\n' "$OS" "$ARCH" >"$1/$ASSET"
	printf '%s  %s\n' "$(sha "$1/$ASSET")" "$ASSET" >"$1/SHA256SUMS"
}

run_install() { # $1 release dir, $2 install dir; extra env via caller
	GENTLE_MOBILE_HUB_DOWNLOAD_BASE="file://$1" INSTALL_DIR="$2" sh "$INSTALL" >"$WORK/out" 2>"$WORK/err"
}

# 1. success
REL="$WORK/rel-ok"; DEST="$WORK/bin-ok"
make_release "$REL"
if run_install "$REL" "$DEST" && [ -x "$DEST/gentle-mobile-hub" ] && grep -q "9.9.9" "$WORK/out"; then
	mode=$(ls -l "$DEST/gentle-mobile-hub" | cut -c1-10)
	if [ "$mode" = "-rwxr-xr-x" ]; then ok "installs an executable 0755 binary and prints its version"; else ko "mode was $mode"; fi
	if grep -q "doctor" "$WORK/out"; then ok "prints the doctor next step"; else ko "missing doctor hint"; fi
else
	ko "success install"; cat "$WORK/err"
fi

# 1b. plain directory base works too
DEST="$WORK/bin-dir"
if GENTLE_MOBILE_HUB_DOWNLOAD_BASE="$REL" INSTALL_DIR="$DEST" sh "$INSTALL" >/dev/null 2>&1 && [ -x "$DEST/gentle-mobile-hub" ]; then ok "accepts a plain directory as download base"; else ko "plain directory base"; fi

# 2. checksum mismatch
REL="$WORK/rel-bad"; DEST="$WORK/bin-bad"
make_release "$REL"
echo tampered >>"$REL/$ASSET"
if run_install "$REL" "$DEST"; then ko "checksum mismatch must fail"; else
	if grep -qi "checksum" "$WORK/err" && [ ! -e "$DEST/gentle-mobile-hub" ]; then ok "refuses a checksum mismatch and installs nothing"; else ko "mismatch message or leftover file"; fi
fi

# 3. missing entry in SHA256SUMS
REL="$WORK/rel-missing"; DEST="$WORK/bin-missing"
make_release "$REL"
printf '%s  %s\n' "0000000000000000000000000000000000000000000000000000000000000000" "other-asset" >"$REL/SHA256SUMS"
if run_install "$REL" "$DEST"; then ko "missing checksum entry must fail"; else
	if grep -q "$ASSET" "$WORK/err" && [ ! -e "$DEST/gentle-mobile-hub" ]; then ok "refuses when SHA256SUMS has no entry and installs nothing"; else ko "missing entry message or leftover file"; fi
fi

# 4. unsupported arch and OS
DEST="$WORK/bin-arch"
if GENTLE_MOBILE_HUB_UNAME_M=riscv64 run_install "$WORK/rel-ok" "$DEST"; then ko "unsupported arch must fail"; else
	if grep -qi "unsupported" "$WORK/err" && [ ! -e "$DEST/gentle-mobile-hub" ]; then ok "rejects an unsupported architecture"; else ko "arch message"; fi
fi
if GENTLE_MOBILE_HUB_UNAME_S=SunOS run_install "$WORK/rel-ok" "$DEST"; then ko "unsupported OS must fail"; else
	if grep -qi "unsupported" "$WORK/err" && [ ! -e "$DEST/gentle-mobile-hub" ]; then ok "rejects an unsupported OS"; else ko "os message"; fi
fi

# 5. replacing an existing install keeps the old binary on failure
DEST="$WORK/bin-keep"; mkdir -p "$DEST"; printf 'old\n' >"$DEST/gentle-mobile-hub"
if run_install "$WORK/rel-bad" "$DEST"; then ko "tampered upgrade must fail"; else
	if [ "$(cat "$DEST/gentle-mobile-hub")" = "old" ]; then ok "a failed upgrade leaves the previous binary untouched"; else ko "previous binary was replaced"; fi
fi

printf '%s passed, %s failed (%s)\n' "$pass" "$fail" "$(basename "$(readlink -f /proc/$$/exe 2>/dev/null || echo sh)")"
[ "$fail" -eq 0 ]
