#!/bin/sh
# Usage: scripts/check-docker.sh <image> [<older image>]
#
# Tries a finished Docker image the way people run it, and prints PASS or FAIL for
# each part:
#   - every kind of comic opens: check-server.sh with this image as the server;
#   - it runs as docs/DOCKER.md says, asks for the password, and gets healthy;
#   - PUID and PGID: LCS and its files belong to that user;
#   - someone who has a library already updates, also from <older image>, and keeps
#     series and reading places, with and without PUID.
# Needs Docker and Go, and takes about a minute. It uses its own containers, ports
# and temporary folders, and leaves none behind.
set -eu
IMAGE="${1:?usage: check-docker.sh <image> [<older image>]}"
OLD="${2:-}"
cd "$(dirname "$0")/.."
RUN="lcs-check-$$"
W="$(mktemp -d)"
UIDS=10001 GIDS=10002
clean() {
	ids=$(docker ps -aq --filter "label=$RUN") && [ -z "$ids" ] || docker rm -fv $ids >/dev/null
	# What the containers made belongs to others.
	docker run --rm --entrypoint sh -v "$W:/w" "$IMAGE" -c 'rm -rf /w/*' 2>/dev/null || true
	rm -rf "$W"
}
trap clean EXIT
trap 'exit 1' INT TERM
bad=0
ok() { echo "PASS  $1"; }
no() { echo "FAIL  $1"; bad=1; }
is() { # <what> <got> <want>
	if [ "$2" = "$3" ]; then ok "$1"; else no "$1: got '$2', want '$3'"; fi
}

# --- every kind of comic, beside the rest
# The server's own test starts this as it would start gutter-server. Its folders
# have the same names inside.
mkdir "$W/tmp"
chmod 755 "$W"
cat >"$W/server" <<EOF
#!/bin/sh
exec docker run --rm --label $RUN --network host -v "$W/tmp:$W/tmp" -w "\$PWD" \\
	-e GUTTER_AUTH=off -e PUID=$(id -u) -e PGID=$(id -g) --entrypoint gutter $IMAGE "\$@"
EOF
chmod +x "$W/server"
(TMPDIR="$W/tmp" scripts/check-server.sh "$W/server" >"$W/comics.txt" 2>&1 || echo bad >"$W/comics.bad") &
comics=$!

# --- a small library with a real comic of each kind
L="$W/comics"
for s in Zip Rar Pdf Book; do mkdir -p "$L/$s"; done
cp server/testdata/test.cbz "$L/Zip/Zip 001.cbz"
cp archive/testdata/rar5.cbr "$L/Rar/Rar 001.cbr"
cp archive/testdata/owner-only.pdf "$L/Pdf/Pdf 001.pdf"
cp archive/testdata/epub/calibre.epub "$L/Book/Book 001.epub"
chmod -R a+rX "$L"
id() { printf %s "$1" | base64 | tr '+/' '-_' | tr -d '=\n'; }

need=4 # series to wait for
PORT=8081 # the server's own
# server <name> <image> <data folder> [docker options]: starts it, waits, and sets U
# to its address.
server() {
	name="$RUN-$1" image="$2" data="$3"
	shift 3
	docker run -d --name "$name" --label "$RUN" -e GUTTER_PASSWORD=check-pass -p "127.0.0.1::$PORT" \
		-v "$L:/comics:ro" -v "$data:/data" "$@" "$image" >/dev/null
	U="http://$(docker port "$name" "$PORT/tcp" | head -1)"
	asked=""
	for i in $(seq 60); do
		[ "$(code "$U/healthz")" = 200 ] && [ "$(ask "$U/library/refresh/status" | grep -c '"is_scanning":false')" = 1 ] &&
			[ "$(series)" -ge "$need" ] && return
		# An updated server knows more kinds of comics, and looks at its next scan.
		[ -n "$asked" ] || [ "$(code "$U/healthz")" != 200 ] || { ask -X POST "$U/library/refresh" >/dev/null; asked=1; }
		sleep 0.5
	done
	docker logs "$name" 2>&1 | tail -20
	no "$name: it started and found its $need series"
}
code() { curl -s -o /dev/null -m 20 -w '%{http_code}' "$@" || true; }
ask() { curl -s -m 20 -u x:check-pass "$@" || true; }
series() { ask "$U/library" | grep -o '"folder_path"\|"folderPath"' | wc -l | tr -d ' '; }
stop() { docker stop -t 20 "$RUN-$1" >/dev/null; }
place() { ask "$U/reading" | grep -c '"current_page":1' || true; }
pages() { # <what>: a page and the cover of each comic are pictures
	for c in "Zip/Zip 001.cbz" "Rar/Rar 001.cbr" "Pdf/Pdf 001.pdf" "Book/Book 001.epub"; do
		for part in pages/0 cover; do
			got=$(curl -s -m 60 -u x:check-pass -o "$W/picture" -w '%{http_code} %{content_type}' "$U/comics/$(id "$c")/$part" || true)
			case "$got" in "200 image/"*) [ -s "$W/picture" ] && continue ;; esac
			no "$1: $part of $c: $got $(head -c 200 "$W/picture" | tr -d '\000')"
			return
		done
	done
	ok "$1: a page and the cover of a CBZ, CBR, PDF and ePUB"
}
owner() { docker run --rm --entrypoint stat -v "$1:/w" "$IMAGE" -c %u:%g "/w/$2"; }
others() { # files in a data folder that are not the chosen user's
	docker run --rm --entrypoint sh -v "$1:/w" "$IMAGE" -c "find /w ! -user $UIDS -o ! -group $GIDS" | head -5
}
save() {
	ask -X PUT -H 'Content-Type: application/json' -d '{"current_page":1,"total_pages":3}' "$U/reading/$(id "Zip/Zip 001.cbz")" >"$W/saved"
	[ "$(place)" = 1 ] || no "$name: it saved a reading place: $(cat "$W/saved")"
}

# --- as in the guide, without a user
mkdir "$W/plain"
server plain "$IMAGE" "$W/plain"
is "The health address needs no password" "$(code "$U/healthz")" 200
is "The library needs a password" "$(code "$U/library")" 401
is "A wrong password is refused" "$(code -u x:wrong "$U/library")" 401
is "The right password opens the library" "$(code -u x:check-pass "$U/library")" 200
pages "Without PUID"
save
is "Without PUID it runs as before" "$(docker exec "$RUN-plain" stat -c %u /proc/1)" 0
if ask "$U/" | grep -q 'github.com/rthaines211/local-comic-server/tree/[0-9a-f]\{40\}"'; then ok "The status page links to the code of this version"; else no "The status page links to the code of this version"; fi
docker exec "$RUN-plain" cat /usr/share/licenses/gutter/LICENSES.txt >"$W/licenses" || true
missing=$(docker exec "$RUN-plain" cat /usr/local/bin/gutter >"$W/gutter" && go version -m "$W/gutter" | awk '$1 == "dep" { print $2 }' |
	while read -r m; do grep -qF "=== $m" "$W/licenses" || echo "$m"; done)
is "The licenses of all modules in the server are in the image" "$missing" ""
for p in musl busybox; do
	grep -q "^$p [0-9].*: ." "$W/licenses" || no "The license list names the Alpine package $p"
done
docker exec "$RUN-plain" gutter -config /data/config.yaml -backup /data/copy.db >"$W/backup" 2>&1 || no "A backup beside the running server: $(tail -3 "$W/backup")"
if [ "$(docker exec "$RUN-plain" head -c 15 /data/copy.db)" = "SQLite format 3" ]; then ok "A backup beside the running server"; else no "The backup is a library"; fi
stop plain
is "It stops when Docker tells it to" "$(docker inspect -f '{{.State.ExitCode}}' "$RUN-plain")" 0

if timeout 60 docker run --rm --label "$RUN" "$IMAGE" >/dev/null 2>&1; then no "It refuses to start without a password"; else ok "It refuses to start without a password"; fi
# Docker asks for the health every 30 seconds; the command it uses is tried now.
health=$(docker image inspect -f '{{if .Config.Healthcheck}}{{index .Config.Healthcheck.Test 1}}{{end}}' "$IMAGE")

# --- an update of that library, now with a user
server user "$IMAGE" "$W/plain" -e PUID=$UIDS -e PGID=$GIDS
is "With PUID it runs as that user" "$(docker exec "$RUN-user" stat -c %u:%g /proc/1)" "$UIDS:$GIDS"
is "The library made before belongs to that user" "$(others "$W/plain")" ""
is "The comics keep their owner" "$(owner "$L" "Rar/Rar 001.cbr")" "$(id_of=$(stat -c %u:%g "$L/Rar/Rar 001.cbr" 2>/dev/null || stat -f %u:%g "$L/Rar/Rar 001.cbr"); echo "$id_of")"
is "The reading place is still there" "$(place)" 1
pages "With PUID"
well() { # <what> <container>: Docker's own health check says so
	if [ -n "$health" ] && docker exec "$RUN-$2" sh -c "$health" >"$W/health" 2>&1; then ok "$1"; else no "$1: $(head -c 300 "$W/health")"; fi
}
well "Docker's own health check" user
stop user

# --- another port, in the settings
mkdir "$W/port"
echo "port: 9393" >"$W/port/config.yaml"
chmod -R a+rwX "$W/port"
PORT=9393
server port "$IMAGE" "$W/port"
well "Docker's own health check on another port" port
# Changed while it runs: that counts from the next start, and it's well until then.
docker exec "$RUN-port" sed -i 's/9393/9494/' /data/config.yaml
well "Docker's own health check after the port was changed in the settings" port
stop port
PORT=8081

# --- a new library with a user, and going back to none
mkdir "$W/fresh"
server fresh "$IMAGE" "$W/fresh" -e PUID=$UIDS -e PGID=$GIDS
pages "A new library with PUID"
is "All its files belong to that user" "$(others "$W/fresh")" ""
save
stop fresh
server back "$IMAGE" "$W/fresh"
is "Without PUID again it keeps the reading place" "$(place)" 1
stop back

# --- from an older image
if [ -n "$OLD" ]; then
	mkdir "$W/old"
	need=2 # the first versions listed no such PDF and no ePUB
	server old "$OLD" "$W/old"
	need=4
	save
	stop old
	server updated "$IMAGE" "$W/old"
	is "Updated from $OLD: the reading place" "$(place)" 1
	pages "Updated from $OLD"
	stop updated
	server updateduser "$IMAGE" "$W/old" -e PUID=$UIDS -e PGID=$GIDS
	is "Updated from $OLD, with PUID: the reading place" "$(place)" 1
	is "Updated from $OLD, with PUID: all files belong to that user" "$(others "$W/old")" ""
	stop updateduser
fi

wait $comics
echo
cat "$W/comics.txt"
[ ! -f "$W/comics.bad" ] || bad=1
echo
[ $bad = 0 ] || { echo "FAIL: this image isn't fit to give to people."; exit 1; }
echo "This image is fine."
