#!/usr/bin/env bash
#
# Gets what the catalog check compares LCS's catalog with, into a folder: the
# official rules of OPDS 1.2, KOReader's catalog reader and Foliate's. Thorium's
# comes from npm. Each at a fixed commit, so that a check fails for what changed
# here, not there. None of it is in this repository, because KOReader's license
# (AGPL) differs from ours.
#
#   server/testdata/opds/fetch.sh ~/opds-readers
#   sudo apt-get install jing luajit lua-socket
#   OPDS_READERS=~/opds-readers go test ./server -run OPDSInOtherReaders -v
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
to=${1:?say which folder to put them in}
mkdir -p "$to"

get() { # repository, commit, file, its SHA-256
  local out="$to/$(basename "$3")"
  curl -fsSL --retry 5 --retry-all-errors "https://raw.githubusercontent.com/$1/$2/$3" -o "$out"
  echo "$4  $out" | sha256sum -c --quiet
}

specs=8fda670fc72f110abcf68ad5d26e99ecfeeabf03
get opds-community/specs $specs schema/1.2/opds.rnc cad97b25a0fb3f79c0ae16279c0fcb899c3d8c05535f9f34289bfdb661b2168c
# As published, the rules forbid the letters r and t in an address: a line
# break, a return and a tab lost two of their backslashes.
sed -i 's/\\nrt\]/\\n\\r\\t]/' "$to/opds.rnc"
grep -qF '\n\r\t]' "$to/opds.rnc"
get zetaben/opds-validator 3497e642bacf1450a4bb8e505f3580fd2aa2165b res/atom.rnc e9379c38cb4b465baf577c271650c57c8d0e25789b38f31b66fbf90b0479f506

koreader=0930c1dd3f03ab72c0a754904a9a56ec87cd5700
get koreader/koreader $koreader plugins/opds.koplugin/opdsparser.lua c2c1aed05e72804cf0dc25549369c8aa2004277eb6860ab6d0c774591b71fa78
get koreader/koreader $koreader plugins/opds.koplugin/opdsbrowser.lua a87055533376ff5bc85e05378fac8c9ead66588694b87fccc4854ebdc041f5b7
get koreader/koreader $koreader frontend/luxl.lua cebea99623470bed4b01e486a20914b36dac1084fc35280c432993e58c4ad4dc

foliate=78914aef4466eb960965702401634c2cb348e9b1
get johnfactotum/foliate-js $foliate opds.js 4b9f2a8f77ba191e1bb892032fd21a4e2ca14e5ff0b14239421d331556fa352f
get johnfactotum/foliate-js $foliate uri-template.js 28bd96a9960cbfb07e14d4b9e9f334f28d1c3c96cbd8d58880631dcb1387e9f6

cp "$here/package.json" "$here/package-lock.json" "$here"/*.mjs "$here"/*.lua "$to"
(cd "$to" && npm ci --ignore-scripts --no-audit --no-fund)
