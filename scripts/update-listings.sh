#!/bin/sh
# Usage: scripts/update-listings.sh <version> "<what's new, in one line>" [<date, 2027-01-31>]
#        scripts/update-listings.sh --check
#
# Puts a released server version in all three listings: Homebrew, CasaOS and Unraid.
# Run it once the tag is on GitHub and its Docker image is there; it stops when either
# isn't. It changes files here and sends nothing: at the end it says where each goes.
# --check says which version each listing has, and fails when they aren't the same.
#
# LISTINGS_TRIAL=<a tar.gz> tries it with a version that isn't released: that file
# stands in for the download, and nothing is asked of anyone.
set -eu
cd "$(dirname "$0")/.."
brew=packaging/homebrew/gutter-server.rb
casa=packaging/casaos/GutterServer/docker-compose.yml
unraid=templates/gutter-server.xml
REPO=rthaines211/local-comic-server
IMAGE=rthaines211/gutter-server
stop() { echo "$*" >&2; exit 1; }

versions() {
	sed -n 's|^  url ".*/v\([0-9.]*\)\.tar\.gz"$|Homebrew \1|p' $brew
	sed -n "s|^    image: ghcr.io/$IMAGE:\(.*\)\$|CasaOS \1|p; s|^  version: \(.*\)\$|CasaOS \1|p" $casa | sort -u
	sed -n 's|^  <Changes>\([0-9.]*\): .*|Unraid \1|p' $unraid
}
check() {
	versions
	[ "$(versions | wc -l | tr -d ' ')" = 3 ] && [ "$(versions | cut -d' ' -f2 | sort -u | wc -l | tr -d ' ')" = 1 ] ||
		stop "The listings don't name one and the same version."
}
if [ "${1:-}" = --check ]; then check; exit 0; fi

V="${1:?usage: update-listings.sh <version> <what is new> [<date>]}"
NEW="${2:?say in one line what is new, for someone who reads comics}"
D="${3:-$(date -u +%Y-%m-%d)}"
echo "$V" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || stop "$V isn't a version such as 0.3.0"
echo "$D" | grep -Eq '^20[0-9]{2}-[0-9]{2}-[0-9]{2}$' || stop "$D isn't a date such as 2027-01-31"
case "$NEW" in *[\"\\\<\>\&\|]* | *"
"*) stop 'What is new has to be one line, without " \ < > & or |' ;; esac

url="https://github.com/$REPO/archive/refs/tags/v$V.tar.gz"
if [ -n "${LISTINGS_TRIAL:-}" ]; then
	tar="$LISTINGS_TRIAL"
else
	tar="$(mktemp)"
	trap 'rm -f "$tar"' EXIT
	curl -fsSL --retry 2 -o "$tar" "$url" || stop "v$V isn't on GitHub yet: $url"
	token="$(curl -fsSL "https://ghcr.io/token?scope=repository:$IMAGE:pull" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')"
	index="$(curl -fsSL -H "Authorization: Bearer $token" -H 'Accept: application/vnd.oci.image.index.v1+json' \
		"https://ghcr.io/v2/$IMAGE/manifests/$V")" || stop "The Docker image $V isn't there yet. Wait for the ci run of the tag."
	for kind in amd64 arm64; do
		echo "$index" | grep -q "\"architecture\": *\"$kind\"" || stop "The Docker image $V has no $kind in it."
	done
fi
SHA="$( (sha256sum "$tar" 2>/dev/null || shasum -a 256 "$tar") | cut -d' ' -f1)"

edit() { f="$1"; shift; sed "$@" "$f" >"$f.new"; cat "$f.new" >"$f"; rm "$f.new"; }
edit $brew -e "s|^  url \".*\"|  url \"$url\"|" -e "s|^  sha256 \".*\"|  sha256 \"$SHA\"|"
edit $casa -e "s|^\(    image: ghcr.io/$IMAGE:\).*|\1$V|" -e "s|^  version: .*|  version: $V|" \
	-e "s|^  update_at: .*|  update_at: \"$D\"|" -e "/^  release_notes:/,/en_US:/s|^    en_US: .*|    en_US: \"$NEW\"|"
edit $unraid -e "s|^  <Changes>.*</Changes>|  <Changes>$V: $NEW</Changes>|"
check
cat <<END

Changed here only. To reach people (packaging/README.md has each in full):
  Homebrew: copy $brew to Formula/ in rthaines211/homebrew-tap.
  CasaOS:   copy packaging/casaos/GutterServer/ to Apps/GutterServer/ in your fork of
            IceWhaleTech/CasaOS-AppStore and open a pull request.
  Unraid:   nothing more once this is on main. Its template takes the newest image by itself.
END
