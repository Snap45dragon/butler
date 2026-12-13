#!/bin/sh
# flash.sh builds and installs the Bluetooth proxy's firmware, taking its name,
# address, key and update password from secrets.env. Run on your computer with ESPHome
# installed (or set ESPHOME to its path); the first time over USB, later over the
# network:
#
#   deploy/esphome/flash.sh
set -eu

here=$(cd "$(dirname "$0")" && pwd)
set -a
. "$here/../../secrets.env"
set +a
exec "${ESPHOME:-esphome}" run "$here/bluetooth-proxy.yaml" "$@"
