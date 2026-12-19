#!/bin/sh
# build.sh packages butler as a Python wheel and puts it, with the files
# install.sh needs, in bin/deploy. Needs only python3:
#
#   deploy/build.sh
#
# Then copy bin/deploy to the server and run install.sh there as root.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
out=$root/bin/deploy

rm -rf "$out" build  # stale build/ output would ship deleted modules
mkdir -p "$out"
cd "$root"
python3 -m pip wheel --quiet --no-deps --wheel-dir "$out" .
cp deploy/install.sh deploy/install-cert deploy/apply-secrets deploy/butler.service "$out/"
echo "build.sh: packaged butler in bin/deploy"
