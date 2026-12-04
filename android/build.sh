#!/bin/sh
# Builds the Go core into an AAR and the app into an APK.
#   android/build.sh [debug|release]      default: release
# Needs Go, a JDK and an Android SDK with an NDK in $ANDROID_HOME.
set -eu

variant=${1:-release}
case $variant in
debug) task=assembleDebug ;;
release) task=assembleRelease ;;
*) echo "usage: $0 [debug|release]" >&2; exit 2 ;;
esac
: "${ANDROID_HOME:?set ANDROID_HOME to the Android SDK}"

here=$(cd "$(dirname "$0")" && pwd)
cd "$here/.."

# gomobile and gobind at the version go.mod pins, not whatever is in PATH.
bin=$here/build/bin
mkdir -p "$bin" "$here/app/libs"
go build -o "$bin/" golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
PATH=$bin:$PATH gomobile bind -target=android/arm64 -androidapi 33 \
	-javapkg com.github.kanocz.lansync.core \
	-o "$here/app/libs/lansync.aar" ./mobile

cd "$here"
./gradlew --console=plain "$task"
ls -l "$here/app/build/outputs/apk/$variant/"*.apk
