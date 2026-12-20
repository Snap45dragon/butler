#!/bin/sh
# flash.sh builds and installs a Bluetooth proxy's firmware, taking its name, address,
# key and update password from secrets.env. Run on your computer with ESPHome installed
# (or set ESPHOME to its path); the first time over USB, later over the network:
#
#   deploy/esphome/flash.sh         # the first door's proxy (BUTLER_PROXY_HOST)
#   deploy/esphome/flash.sh 2       # the second door's (BUTLER_PROXY_2_HOST, PROXY_2_NAME, …)
#   deploy/esphome/flash.sh --wifi  # an ESP32 DevKit on Wi-Fi (bluetooth-proxy-wifi.yaml)
#                                   # instead of the Atom PoE on Ethernet; also with 2
set -eu

here=$(cd "$(dirname "$0")" && pwd)
n=
case "${1:-}" in
[2-4])
	n=$1
	shift
	;;
esac
config=bluetooth-proxy.yaml
if [ "${1:-}" = --wifi ]; then
	config=bluetooth-proxy-wifi.yaml
	shift
fi
set -a
. "$here/../../secrets.env"
if [ -n "$n" ]; then
	# Door n's proxy: its own address and name; the key and update password are shared
	# unless BUTLER_PROXY_n_KEY is set.
	eval "BUTLER_PROXY_HOST=\${BUTLER_PROXY_${n}_HOST:?BUTLER_PROXY_${n}_HOST is empty in secrets.env}"
	eval "BUTLER_PROXY_KEY=\${BUTLER_PROXY_${n}_KEY:-\$BUTLER_PROXY_KEY}"
	eval "PROXY_NAME=\${PROXY_${n}_NAME:-bluetooth-proxy-$n}"
	eval "PROXY_FRIENDLY_NAME=\${PROXY_${n}_FRIENDLY_NAME:-Bluetooth Proxy $n}"
fi
set +a
exec "${ESPHOME:-esphome}" run "$here/$config" "$@"
