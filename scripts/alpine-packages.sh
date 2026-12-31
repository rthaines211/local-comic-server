#!/bin/sh
# Lists the Alpine packages in this image, each with its version, license and home
# page. Run while the image is built (Dockerfile): Alpine's packages leave their
# license texts out, and name the license instead.
set -eu
echo "=== Alpine Linux packages"
echo "The base system of this image. The code of each package is at"
echo "https://gitlab.alpinelinux.org/alpine/aports and on its own home page."
echo
awk '
	/^P:/ { name = substr($0, 3) }
	/^V:/ { version = substr($0, 3) }
	/^L:/ { license = substr($0, 3) }
	/^U:/ { home = substr($0, 3) }
	/^$/  { if (name != "") print name " " version ": " license " (" home ")"; name = version = license = home = "" }
	END   { if (name != "") print name " " version ": " license " (" home ")" }
' "${1:-/lib/apk/db/installed}"
