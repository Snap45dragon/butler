#!/bin/sh
# build.sh builds butler and lego for the Proxmox server and puts them, with
# the files install.sh needs, in bin/deploy:
#
#   deploy/build.sh                 # Linux on amd64 (most servers)
#   GOARCH=arm64 deploy/build.sh    # Linux on arm64
#
# Then copy bin/deploy to the server and run install.sh there as root.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
out=$root/bin/deploy
arch=${GOARCH:-amd64}
lego=github.com/go-acme/lego/v5@v5.6.0

rm -rf "$out"
mkdir -p "$out"
cd "$root"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "$out/butler" ./cmd/butler

# lego is built from source at a pinned version. Go checks the download
# against the public checksum database, so the source is the published one.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
src=$(cd "$tmp" && go mod download -json "$lego" | sed -n 's/^[[:space:]]*"Dir": "\(.*\)",$/\1/p')
if [ -z "$src" ]; then
	echo "build.sh: could not download $lego" >&2
	exit 1
fi
(cd "$src" && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "$out/lego" .)

cp deploy/install.sh deploy/install-cert deploy/butler.env.example \
	deploy/butler.service deploy/butler-cert.service deploy/butler-cert.timer "$out/"
echo "build.sh: built for linux/$arch in bin/deploy"
