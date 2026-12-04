#!/bin/sh
# Builds macos/build/lansync.app for the architecture of this machine.
#
# The bundle is signed with the first "Apple Development" certificate in
# the keychain, or with $CODESIGN_IDENTITY. A stable identity keeps the
# Location and folder permissions across rebuilds. Without a certificate
# the signature is ad hoc and macOS asks again after every build.
#
# No hardened runtime: with it Location needs an entitlement, and the
# app is not notarized anyway.
set -eu
cd "$(dirname "$0")"
app=build/lansync.app

swift build -c release
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp .build/release/LansyncMenu "$app/Contents/MacOS/"
(cd .. && go build -o "macos/$app/Contents/MacOS/lansync" ./cmd/lansync)
cp Info.plist "$app/Contents/"
cp ../dist/examples/client.json "$app/Contents/Resources/"

id=${CODESIGN_IDENTITY:-$(security find-identity -v -p codesigning | awk '/Apple Development/ { print $2; exit }')}
codesign --force --sign "${id:--}" "$app/Contents/MacOS/lansync"
codesign --force --sign "${id:--}" "$app"
echo "built macos/$app"
