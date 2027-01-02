#!/bin/bash
# Starts the trial server: fetches the comics of comics.tsv once, makes a CBZ of each
# with its details inside, and starts LCS for looking only.
#   trial/start.sh             fetch what is missing, then start
#   trial/start.sh --comics    only the comics, in trial/library/comics
#   trial/start.sh --stop      stop it; the comics stay
set -euo pipefail
cd "$(dirname "$0")"
L=library
for tool in curl zip; do
	command -v $tool >/dev/null || { echo "This needs $tool. Install it, then start again."; exit 1; }
done
if [ "${1:-}" != --comics ]; then
	docker compose version >/dev/null 2>&1 || { echo "This needs Docker with Compose. Install it, then start again."; exit 1; }
fi
if [ "${1:-}" = --stop ]; then
	docker compose down
	exit
fi

sha() { if command -v sha1sum >/dev/null; then sha1sum "$1"; else shasum "$1"; fi | cut -d' ' -f1; }
xml() { printf %s "$1" | sed 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g'; }

# One page at a time, and as slowly as Wikimedia asks: it turns hurried programs away.
get() { # <address> <file> <sha1>
	[ -f "$2" ] && [ "$(sha "$2")" = "$3" ] && return
	local try code wait
	for try in $(seq 30); do
		code=$(curl -sS -L -A "LCS-trial/1.0" -D "$2.head" -o "$2.part" -w '%{http_code}' "$1" || true)
		if [ "$code" = 200 ]; then
			if [ "$(sha "$2.part")" != "$3" ]; then
				rm -f "$2.part" "$2.head"
				printf "\nLeft out, because it isn't the page we looked at anymore: %s\n" "$1"
				return
			fi
			mv "$2.part" "$2"
			rm -f "$2.head"
			sleep 1
			return
		fi
		wait=$(grep -i '^retry-after:' "$2.head" 2>/dev/null | tr -dc 0-9 || true)
		[ "${wait:-0}" -ge 10 ] || wait=10
		sleep "$wait"
	done
	echo "Wikimedia didn't give this page (answer $code): $1"
	echo "Start again later: what is here already isn't fetched twice."
	exit 1
}

mkdir -p $L/pages $L/comics $L/data
total=$(grep -vc '^#' comics.tsv)
n=0
# A few pages only say the year they were printed in.
day() {
	echo "  <Year>${date%%-*}</Year>"
	[ "$date" != "${date%%-*}" ] || return 0
	echo "  <Month>$((10#$(echo "$date" | cut -d- -f2)))</Month>"
	echo "  <Day>$((10#$(echo "$date" | cut -d- -f3)))</Day>"
}
make_comic() { # the pages of $file are in $L/pages/$file
	[ -n "${file:-}" ] || return 0
	local out="$L/comics/$series ($began)/$file.cbz"
	[ -f "$out" ] && return 0
	ls "$L/pages/$file/"[0-9]* >/dev/null 2>&1 || return 0
	mkdir -p "$(dirname "$out")"
	cat >"$L/pages/$file/ComicInfo.xml" <<END
<?xml version="1.0" encoding="utf-8"?>
<ComicInfo>
  <Title>$(xml "$title")</Title>
  <Series>$(xml "$series")</Series>
  <Number>$number</Number>
  <Volume>$began</Volume>
  <Summary>$(xml "$about")</Summary>
$(day)
  <Writer>$(xml "$artist")</Writer>
  <Penciller>$(xml "$artist")</Penciller>
  <Publisher>$(xml "$publisher")</Publisher>
  <Genre>Humor</Genre>
  <Web>https://commons.wikimedia.org/</Web>
</ComicInfo>
END
	(cd "$L/pages/$file" && rm -f ../new.cbz && zip -q -X -0 ../new.cbz ./*)
	mv "$L/pages/new.cbz" "$out"
}
file=
while IFS=$'\t' read -r s b num d t art pub abt page sum url; do
	case "$s" in '#'* | '') continue ;; esac
	f="$s $(printf %03d "$num")"
	if [ "$f" != "$file" ]; then
		make_comic
		file=$f series=$s began=$b number=$num date=$d title=$t artist=$art publisher=$pub about=$abt
		mkdir -p "$L/pages/$file"
	fi
	n=$((n + 1))
	printf '\rComics: page %d of %d ' "$n" "$total"
	get "$url" "$L/pages/$file/$(printf %03d "$page").${url##*.}" "$sum"
done <comics.tsv
make_comic
echo
[ "${1:-}" != --comics ] || exit 0

export PUID=${PUID:-$(id -u)} PGID=${PGID:-$(id -g)}
[ "$PUID" != 0 ] || PUID=1000 PGID=1000
docker compose up -d --build
port=${LCS_TRIAL_PORT:-8082}
for _ in $(seq 60); do
	curl -fsS -o /dev/null -u "x:${LCS_TRIAL_PASSWORD:-free-old-comics}" "http://127.0.0.1:$port/library" 2>/dev/null && break
	sleep 1
done
echo "The trial library is open: http://<this computer's address>:$port"
echo "Any name, password: ${LCS_TRIAL_PASSWORD:-free-old-comics}"
