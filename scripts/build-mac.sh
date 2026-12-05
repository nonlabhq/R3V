#!/bin/sh
# Builds the Mac app and CLI, for this Mac's processor.
#
#   scripts/build-mac.sh [stable|nightly]
#
# The version comes from internal/version/version.go. nightly builds the
# Nightly channel (see build-windows.ps1). Needs: Go, Node.js (npm), the
# Xcode command line tools. Output: dist/R3V.app (with the CLI inside, at
# Contents/MacOS/bin/r3v) and dist/bin/r3v.
#
# The app is signed for this Mac only (ad hoc), not with a Developer ID and
# not notarised: a build to try, not one to hand out.
set -eu

channel="${1:-stable}"
root="$(cd "$(dirname "$0")/.." && pwd)"
numver="$(sed -n 's/.*Version = "\([0-9]*\.[0-9]*\.[0-9]*\)".*/\1/p' "$root/internal/version/version.go" | head -1)"
[ -n "$numver" ] || { echo "no version in internal/version/version.go" >&2; exit 1; }
version="$numver"
tags="production"
xflags=""
case "$channel" in
stable) ;;
nightly)
	build="nightly.$(date -u +%Y%m%d%H%M)"
	version="$numver-$build"
	tags="production,nightly"
	xflags=" -X github.com/nonlabhq/r3v/internal/version.Build=$build"
	;;
*) echo "channel: stable or nightly" >&2; exit 1 ;;
esac
echo "R3V $version ($channel)"

dist="$root/dist"
app="$dist/R3V.app"
rm -rf "$dist"
mkdir -p "$app/Contents/MacOS/bin" "$app/Contents/Resources" "$dist/bin"

echo "== frontend"
cd "$root/desktop/frontend"
[ -d node_modules ] || npm install
npm run build

echo "== desktop app"
cd "$root/desktop"
# The oldest macOS the app runs on (Info.plist's LSMinimumSystemVersion).
export MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
CGO_ENABLED=1 go build -tags "$tags" -trimpath -buildvcs=false -ldflags="-w -s$xflags" \
	-o "$app/Contents/MacOS/R3V" ./cmd/r3v-desktop

echo "== command line tool"
cd "$root"
go build -tags "$tags" -trimpath -buildvcs=false -ldflags="-w -s$xflags" -o "$dist/bin/r3v" ./cmd/r3v
# In bin/: Mac file names ignore case too, so r3v and R3V cannot share a folder.
cp "$dist/bin/r3v" "$app/Contents/MacOS/bin/r3v"

echo "== app bundle"
sed -e "s/@NUMVER@/$numver/g" -e "s/@VERSION@/$version/g" \
	"$root/desktop/build/darwin/Info.plist" >"$app/Contents/Info.plist"
cp "$root/desktop/build/darwin/icons.icns" "$app/Contents/Resources/icons.icns"
codesign --force --sign - "$app/Contents/MacOS/bin/r3v"
codesign --force --sign - "$app"

du -sh "$app" "$dist/bin/r3v"
