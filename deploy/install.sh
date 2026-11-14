#!/bin/sh
# install.sh sets up or updates butler on a Debian or Ubuntu server, such as a
# Proxmox container. Run it as root in the folder build.sh made:
#
#   sh install.sh
#
# Running it again after building a new butler is safe: the settings, the
# certificate and the Cloudflare token are kept, and a running butler is
# restarted on the new binary.
set -eu
cd "$(dirname "$0")"

if [ "$(id -u)" -ne 0 ]; then
	echo "install.sh: run this as root" >&2
	exit 1
fi

# butler runs as its own system user, with no shell and no home.
id -u butler >/dev/null 2>&1 ||
	useradd --system --user-group --no-create-home --shell /usr/sbin/nologin butler

install -m 0755 butler lego /usr/local/bin/
install -d -m 0755 /usr/local/lib/butler
install -m 0755 install-cert /usr/local/lib/butler/

install -d -m 0755 /etc/butler
install -d -m 0750 -o root -g butler /etc/butler/tls
install -d -m 0700 /var/lib/lego

# Settings: only the first time, with a new random web token.
if [ ! -e /etc/butler/butler.env ]; then
	token=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
	(umask 077 && sed "s/^BUTLER_WEB_TOKEN=.*/BUTLER_WEB_TOKEN=$token/" butler.env.example >/etc/butler/butler.env)
	echo "install.sh: created /etc/butler/butler.env; set BUTLER_LOCAL_IP in it"
fi

install -m 0644 butler.service butler-cert.service butler-cert.timer /etc/systemd/system/
systemctl daemon-reload

if systemctl is-active --quiet butler; then
	systemctl restart butler
	echo "install.sh: restarted butler"
fi
echo "install.sh: done"
