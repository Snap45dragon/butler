#!/bin/sh
# push-secrets.sh sends secrets.env to the server over SSH, where apply-secrets splits
# it: butler's values to /etc/butler/secrets.env, the Cloudflare token to
# /etc/butler/cloudflare.ini. Run on your computer after install.sh and after every edit:
#
#   deploy/push-secrets.sh root@<server-ip>
set -eu

if [ $# -ne 1 ]; then
	echo "usage: deploy/push-secrets.sh root@<server-ip>" >&2
	exit 2
fi

root=$(cd "$(dirname "$0")/.." && pwd)
# Through stdin, so the secrets never land in a file on the server outside /etc/butler.
ssh "$1" /usr/local/lib/butler/apply-secrets <"$root/secrets.env"
