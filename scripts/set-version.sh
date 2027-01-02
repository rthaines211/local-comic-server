#!/bin/sh
# Usage: scripts/set-version.sh <version> <date, 2027-01-31>
#
# Puts a new server version where it has to stand before it is tagged: the changelog, the
# CasaOS listing, and the examples in the docs. Then it says what is left. The
# Homebrew formula names a file that is there only after the tag: packaging/README.md.
set -eu
V="${1:?usage: set-version.sh <version> <date>}" D="${2:?usage: set-version.sh <version> <date>}"
echo "$V" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || { echo "$V isn't a version such as 0.3.0" >&2; exit 1; }
echo "$D" | grep -Eq '^20[0-9]{2}-[0-9]{2}-[0-9]{2}$' || { echo "$D isn't a date such as 2027-01-31" >&2; exit 1; }
cd "$(dirname "$0")/.."
[ -f "docs/releases/$V.md" ] || { echo "write docs/releases/$V.md first" >&2; exit 1; }
grep -q '^## Unreleased$' CHANGELOG.md || { echo "CHANGELOG.md has no Unreleased" >&2; exit 1; }
grep -q "^## v$V" CHANGELOG.md && { echo "CHANGELOG.md has v$V already" >&2; exit 1; }
edit() { f="$1"; shift; sed "$@" "$f" >"$f.new" && cat "$f.new" >"$f" && rm "$f.new"; }
edit CHANGELOG.md "s/^## Unreleased\$/## Unreleased\\
\\
## v$V, $D\\
\\
How to update: [docs\/releases\/$V.md](docs\/releases\/$V.md)./"
c=packaging/casaos/GutterServer/docker-compose.yml
edit $c -e "s|\(gutter-server:\)[0-9][0-9.]*\$|\1$V|" -e "s/^  version: .*/  version: $V/" -e "s/^  update_at: .*/  update_at: \"$D\"/"
edit "docs/releases/$V.md" -e '/^> Not released yet/,/^$/d'
git --no-pager diff --stat
cat <<EOF

Left, in this order:
  1. Read docs/releases/$V.md again: is it still true?
  2. In $c write one line of release_notes.
  3. Merge to main, wait until every check is green, and only then tag v$V.
     The tag makes the Docker image public.
  4. After the tag: the Homebrew formula (packaging/README.md), the GitHub release with
     docs/releases/$V.md as its text, and .github/workflows/ci.yml: update from $V too.
EOF
