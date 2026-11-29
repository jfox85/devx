#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_NAME="DevX"
APP="$ROOT/build/${APP_NAME}.app"
BIN="$APP/Contents/MacOS/devx-desktop"
RES="$APP/Contents/Resources"
ICON_SRC="$ROOT/build/appicon.png"
ICONSET="$ROOT/build/appicon.iconset"
ICNS="$RES/appicon.icns"

if [[ ! -f "$ICON_SRC" ]]; then
  echo "missing icon source: $ICON_SRC" >&2
  exit 1
fi

# The desktop shell embeds the same Svelte bundle as `devx web`; make sure the
# latest frontend changes are present before the Wails binary is compiled.
(cd "$ROOT/../web/app" && npm ci && npm run build)

rm -rf "$APP" "$ICONSET"
mkdir -p "$APP/Contents/MacOS" "$RES" "$ICONSET"

# Build the Wails binary from the desktop module regardless of the caller's
# working directory. Without the subshell, invoking this script from the repo
# root silently packaged the CLI module as devx-desktop; launching the bundle
# then failed trying to open /dev/tty.
(cd "$ROOT" && go build -tags desktop,production -o "$BIN" .)

# Bundle a devx CLI built from this same source tree next to the desktop binary.
# The shell shells out to `devx` for session create/rm; resolving that from PATH
# is a lottery that can pick up an older install. Because every sessions.json
# mutation is a full read-modify-write, a stale CLI silently drops fields it
# predates (e.g. "pinned") from every session. runSelfExecutable prefers this
# sibling over PATH, so the bundled app can never skew against its own schema.
(
  cd "$ROOT/.."
  # Only release tags published on origin name a version, so a local scratch
  # tag (even v-prefixed) can't leak into the bundled CLI's `devx version`.
  VERSION="$(./scripts/version.sh --dirty 2>/dev/null || echo dev)"
  GIT_COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
  BUILD_DATE="$(date -u '+%Y-%m-%d_%H:%M:%S')"
  go build -ldflags "\
-X github.com/jfox85/devx/version.Version=$VERSION \
-X github.com/jfox85/devx/version.GitCommit=$GIT_COMMIT \
-X github.com/jfox85/devx/version.BuildDate=$BUILD_DATE" \
    -o "$APP/Contents/MacOS/devx" .
)
chmod +x "$APP/Contents/MacOS/devx"

# Convert the existing PWA icon into a proper macOS .icns bundle. macOS ships
# sips/iconutil, so no extra dependency is required.
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" "$ICON_SRC" --out "$ICONSET/icon_${size}x${size}.png" >/dev/null
  dbl=$((size * 2))
  sips -z "$dbl" "$dbl" "$ICON_SRC" --out "$ICONSET/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$ICONSET" -o "$ICNS"
rm -rf "$ICONSET"

cat > "$APP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key><string>en</string>
  <key>CFBundleExecutable</key><string>devx-desktop</string>
  <key>CFBundleIconFile</key><string>appicon.icns</string>
  <key>CFBundleIconName</key><string>appicon</string>
  <key>CFBundleIdentifier</key><string>works.earendil.devx.desktop.spike</string>
  <key>CFBundleName</key><string>DevX</string>
  <key>CFBundleDisplayName</key><string>DevX</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>0.0.0-spike</string>
  <key>CFBundleVersion</key><string>0</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
PLIST

chmod +x "$BIN"

# Optional stable code signature. Without one the bundle keeps the linker's
# ad-hoc signature (identifier "a.out"), so macOS privacy (TCC) treats every
# rebuild as a new app and re-prompts for folder access (e.g. Documents) each
# install. Set DEVX_CODESIGN_IDENTITY to a keychain signing identity — e.g.
# "Developer ID Application: Example, Inc. (TEAMID)" or its SHA-1 — to sign the
# whole bundle with a stable identity so granted permissions survive rebuilds.
# Unset (CI, contributors without a cert) keeps the previous unsigned behavior.
if [[ -n "${DEVX_CODESIGN_IDENTITY:-}" ]]; then
  # Sign nested code first, then the bundle (whose main executable is
  # devx-desktop). No hardened runtime: this is a stable local identity for
  # TCC, not a notarized distribution build.
  codesign --force --timestamp=none \
    --sign "$DEVX_CODESIGN_IDENTITY" --identifier works.earendil.devx.cli \
    "$APP/Contents/MacOS/devx"
  codesign --force --timestamp=none \
    --sign "$DEVX_CODESIGN_IDENTITY" "$APP"
  codesign --verify --strict --deep "$APP"
  echo "Signed $APP with: $DEVX_CODESIGN_IDENTITY"
fi

echo "Built $APP"
echo "Run: open '$APP'"
