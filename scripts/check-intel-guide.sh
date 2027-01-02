#!/bin/bash
# Follows docs/INTEL-MAC.md on a Mac: runs its own gray boxes, in order, from nothing
# to a page of a comic. It writes in the home folder, so only GitHub's Macs run it
# (.github/workflows/intel-guide.yml).
#   scripts/check-intel-guide.sh <version or commit to install>
set -euo pipefail
[ "${CI:-}" = true ] || { echo "Only for a Mac that is thrown away afterwards."; exit 1; }
cd "$(dirname "$0")/.."
V="${1:?usage: check-intel-guide.sh <version or commit>}"
box() { # the gray box after <!-- test: $1 -->
	awk -v want="<!-- test: $1 -->" '
		index($0, want) { on = 1; next }
		on && /^ *```sh$/ { inside = 1; next }
		inside && /^ *```$/ { exit }
		inside { sub(/^   /, ""); print }' docs/INTEL-MAC.md
}
run() {
	echo "--- $1"
	box "$1" >"$RUNNER_TEMP/$1.sh"
	[ -s "$RUNNER_TEMP/$1.sh" ] || { echo "no box: $1"; exit 1; }
	sed "s/@latest/@$V/; /^open /d" "$RUNNER_TEMP/$1.sh" | tee /dev/stderr | bash -eu
}
U=http://127.0.0.1:8081
ask() { curl -sS -u "x:four-words-of-yours" "$@"; }
answers() {
	for _ in $(seq 60); do
		[ "$(ask -o /dev/null -w '%{http_code}' $U/library 2>/dev/null)" = 200 ] && return
		sleep 1
	done
	echo "no answer"; cat ~/Library/LCS/server.log; exit 1
}

uname -m
run install
run folders
mkdir -p ~/Comics/Saga && cp server/testdata/test.cbz ~/Comics/Saga/"Saga 001.cbz"
run settings
run start
answers
for _ in $(seq 30); do ask $U/library | grep -q Saga && break; sleep 1; done
ask $U/library | grep -q Saga || { echo "no series"; cat ~/Library/LCS/server.log; exit 1; }
id=$(printf %s "Saga/Saga 001.cbz" | base64 | tr '+/' '-_' | tr -d '=\n')
ask -f -o "$RUNNER_TEMP/page" $U/comics/$id/pages/0
file "$RUNNER_TEMP/page" | grep -i image
[ "$(curl -s -o /dev/null -w '%{http_code}' $U/library)" = 401 ] || { echo "open without the password"; exit 1; }
ask -X POST -H 'Content-Type: application/json' -d "{\"url\":\"http://10.0.0.5:8081\"}" -f $U/devices/scan-code | grep -q svg
echo "--- it comes back after a crash"
old=$(pgrep -f go/bin/gutter-server); kill -9 "$old"; sleep 12; answers
[ "$(pgrep -f go/bin/gutter-server)" != "$old" ]
run restart
sleep 2; answers
launchctl bootout "gui/$(id -u)/lcs-server"
echo "PASS  docs/INTEL-MAC.md, from nothing to a page"
