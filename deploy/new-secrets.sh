#!/bin/sh
# new-secrets.sh creates secrets.env, the one file holding every butler secret, with a
# random web token, proxy key and proxy update password. Run once on your computer:
#
#   deploy/new-secrets.sh
#
# Then fill in the Cloudflare token and, once you have them, the lock's three values.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
file=$root/secrets.env

if [ -e "$file" ]; then
	echo "new-secrets.sh: $file already exists; edit it instead" >&2
	exit 1
fi

token=$(openssl rand -hex 16)
proxy_key=$(openssl rand -base64 32)
ota=$(openssl rand -hex 16)

(umask 077 && sed \
	-e "s|^BUTLER_WEB_TOKEN=.*|BUTLER_WEB_TOKEN=$token|" \
	-e "s|^BUTLER_PROXY_KEY=.*|BUTLER_PROXY_KEY=$proxy_key|" \
	-e "s|^PROXY_OTA_PASSWORD=.*|PROXY_OTA_PASSWORD=$ota|" \
	"$root/deploy/secrets.env.example" >"$file")
echo "new-secrets.sh: created $file; add CLOUDFLARE_API_TOKEN and the lock's values"
