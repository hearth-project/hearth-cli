#!/usr/bin/env bash
# Build Hearth.app (universal: arm64 + x86_64) and zip it for the server's
# dist directory:  desktop/macos/scripts/build-app.sh [out-dir] [version]
# Needs macOS with Xcode command line tools (Swift 5.9+).
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=${1:-dist}
VERSION=${2:-0.2.1}
LSREGISTER=${LSREGISTER:-/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister}
unregister_app() {
  if [ -x "$LSREGISTER" ] && [ -e "$1" ]; then
    "$LSREGISTER" -u "$1" >/dev/null 2>&1 || true
  fi
}

mkdir -p "$OUT"
# Keep Spotlight from indexing build output as user Applications.
: > "$OUT/.metadata_never_index"
OUT_ABS=$(cd "$OUT" && pwd -P)
DIST_ABS="$(pwd -P)/dist"
case "$OUT_ABS" in
  "$DIST_ABS"/*) : > "$DIST_ABS/.metadata_never_index" ;;
esac
# `--arch a --arch b` needs full Xcode (xcbuild). With only the command line
# tools, build each architecture on its own and join them with lipo.
if [ "$(xcode-select -p 2>/dev/null)" != /Library/Developer/CommandLineTools ]; then
  swift build -c release --arch arm64 --arch x86_64
  BIN=$(swift build -c release --arch arm64 --arch x86_64 --show-bin-path)/Hearth
else
  for a in arm64 x86_64; do
    swift build -c release --triple "$a-apple-macosx13.0"
  done
  BIN=.build/Hearth-universal
  lipo -create -output "$BIN" \
    "$(swift build -c release --triple arm64-apple-macosx13.0 --show-bin-path)/Hearth" \
    "$(swift build -c release --triple x86_64-apple-macosx13.0 --show-bin-path)/Hearth"
fi
APP="$OUT/Hearth.app"
APP_ABS="$OUT_ABS/Hearth.app"
unregister_app "$APP_ABS"
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$BIN" "$APP/Contents/MacOS/Hearth"
sed "s/@VERSION@/$VERSION/g" Resources/Info.plist > "$APP/Contents/Info.plist"
# The icon is drawn by the app itself (Snapshot.icon), then packed as .icns.
ICON_TMP=$(mktemp -d)
trap 'rm -rf "$ICON_TMP"' EXIT
ICONSET="$ICON_TMP/AppIcon.iconset"
mkdir -p "$ICONSET"
"$BIN" --icon "$ICONSET/full.png" >/dev/null
for s in 16 32 128 256 512; do
  sips -z $s $s "$ICONSET/full.png" --out "$ICONSET/icon_${s}x${s}.png" >/dev/null
  sips -z $((s*2)) $((s*2)) "$ICONSET/full.png" --out "$ICONSET/icon_${s}x${s}@2x.png" >/dev/null
done
rm "$ICONSET/full.png"
iconutil -c icns "$ICONSET" -o "$APP/Contents/Resources/AppIcon.icns"
SIGN_ID="${HEARTH_CODESIGN_IDENTITY:--}"
codesign --force --deep --sign "$SIGN_ID" "$APP" # ad hoc by default: no Developer ID needed
(cd "$OUT" && rm -f hearth-menubar-darwin.zip && ditto -c -k --keepParent Hearth.app hearth-menubar-darwin.zip)
unregister_app "$APP_ABS"
case "$OUT_ABS" in
  "$DIST_ABS"|"$DIST_ABS"/*)
    for stale in "$DIST_ABS"/*/Hearth.app; do
      [ "$stale" != "$APP_ABS" ] && unregister_app "$stale"
    done
    ;;
esac
echo "$OUT/hearth-menubar-darwin.zip"
