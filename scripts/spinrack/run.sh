#!/bin/sh
# Runs SpinRack's own code against an older and then a newer server on the same
# library, as when LCS updates: docs/SPINRACK.md.
#
#   scripts/spinrack/run.sh <SpinRack checkout> <older server> <newer server> <library version> [out.json]
#
# The checkout is a git worktree of the spinrack repo at the version to try
# (1.2 is fc2bc8d), after `flutter pub get`. The library is one of
# internal/wholeserver/testdata/updates, made by the older server's version.
set -eu
[ $# -ge 4 ] || { sed -n '2,11p' "$0"; exit 2; }
here=$(cd "$(dirname "$0")" && pwd)
app=$1 library=$(mktemp -d) out=${5:-$PWD/spinrack-against-server.json}
trap 'rm -rf "$library" "$app/test/against_server_test.dart"' EXIT
(cd "$here/../.." && UNPACK_TO="$library" OLD_VERSION="$4" go test -count=1 ./internal/wholeserver -run UnpackOldLibrary)
cp "$here/against_server_test.dart" "$app/test/"
(cd "$app" && LIBRARY="$library" OLD_SERVER="$2" NEW_SERVER="$3" OUT="$out" \
	"${FLUTTER:-flutter}" test --no-pub test/against_server_test.dart)
python3 "$here/compare.py" "$out"
