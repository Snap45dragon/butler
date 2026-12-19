#!/bin/sh
# build.sh makes the signed APK to install on the family's phones: android/butler.apk.
#
#   android/build.sh
#
# Needs the signing key's properties file (android/README.md, "Release build") and,
# for ringing, app/google-services.json. Both stay out of the repo.
set -eu

cd "$(dirname "$0")"
signing=${BUTLER_SIGNING:-$HOME/.config/butler/signing.properties}
[ -f "$signing" ] || { echo "build.sh: no signing key settings at $signing (android/README.md)" >&2; exit 1; }
[ -f app/google-services.json ] || echo "build.sh: no app/google-services.json; this APK won't ring" >&2

./gradlew -q lintRelease testDebugUnitTest assembleRelease
cp app/build/outputs/apk/release/app-release.apk butler.apk
version=$(sed -n 's/.*versionName = "\(.*\)"/\1/p' app/build.gradle.kts)
echo "build.sh: android/butler.apk, version $version, sha256 $(shasum -a 256 butler.apk | cut -c1-16)…"
