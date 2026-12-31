#!/bin/sh
# Usage: scripts/check-server.sh <gutter-server, or an LCS.app with one inside>
#
# Tries a finished server, the very file people get: makes a small library of made-up
# comics of every kind (CBZ, CBR, CB7, CBT, PDF, ePUB; volumes, annuals, mixed and Japanese
# folders; damaged and locked files), lets the server scan it, opens every comic and prints
# PASS or FAIL for each. Everything is in temporary folders and on a free port: no other
# server, library or setting is touched. Needs Go. Takes about 15 seconds.
#
# Use it from the source that the server was built from: a newer one can expect more.
set -eu
S="${1:?usage: check-server.sh <gutter-server or LCS.app>}"
# An LCS from before 1.4 calls it gutter-server.
[ -d "$S" ] && { [ -x "$S/Contents/MacOS/LCS Server" ] && S="$S/Contents/MacOS/LCS Server" || S="$S/Contents/MacOS/gutter-server"; }
[ -f "$S" ] && [ -x "$S" ] || { echo "FAIL: no server at $S" >&2; exit 1; }
S="$(cd "$(dirname "$S")" && pwd)/$(basename "$S")"
cd "$(dirname "$0")/.."
LOG="$(mktemp)"; trap 'rm -f "$LOG"' EXIT
code=0
LCS_SERVER="$S" go test ./internal/wholeserver -count=1 -v -run '^TestAwkwardLibrary$' >"$LOG" 2>&1 || code=$?
sed -n 's/^.*@@ //p' "$LOG" | LC_ALL=C sort
n=$(grep -c '@@ PASS' "$LOG" || true)
# No line at all means that it never got to the comics.
if [ "$code" != 0 ] || [ "$n" = 0 ]; then
	echo
	grep -E '_test\.go:[0-9]+: |^ *--- FAIL|^panic|cannot|^go: ' "$LOG" | grep -v "the end of the server's log" | tail -60
	echo "FAIL: this server isn't fit to give to people."
	exit 1
fi
echo "All $n passed."
