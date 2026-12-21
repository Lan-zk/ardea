#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEFAULT_LIB="${ARDEA_DEV_LIBRARY:-$ROOT_DIR/test-lib}"

INSTALL_BASE="/Applications"
if [[ ! -w "$INSTALL_BASE" ]]; then
  INSTALL_BASE="$HOME/Applications"
  mkdir -p "$INSTALL_BASE"
fi
APP_DIR="$INSTALL_BASE/Ardea Dev.app"

echo "==> Building bin/ardea (CGO_ENABLED=0) & bin/ardea-desktop (-tags dev)"
mkdir -p "$ROOT_DIR/bin"
(
  cd "$ROOT_DIR"
  CGO_ENABLED=0 go build -o "$ROOT_DIR/bin/ardea" ./cmd/ardea
  go build -tags dev -ldflags "-X main.defaultDevLibrary=$DEFAULT_LIB" -o "$ROOT_DIR/bin/ardea-desktop" ./cmd/ardea-desktop
)

echo "==> Packaging $APP_DIR"
TMP_STAGE="$(mktemp -d)"
trap 'rm -rf "$TMP_STAGE"' EXIT

BUNDLE_TMP="$TMP_STAGE/Ardea Dev.app"
mkdir -p "$BUNDLE_TMP/Contents/MacOS" "$BUNDLE_TMP/Contents/Resources"
cp "$ROOT_DIR/bin/ardea-desktop" "$BUNDLE_TMP/Contents/MacOS/ardea-desktop"
chmod +x "$BUNDLE_TMP/Contents/MacOS/ardea-desktop"

cat > "$BUNDLE_TMP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleDisplayName</key>
  <string>Ardea Dev</string>
  <key>CFBundleExecutable</key>
  <string>ardea-desktop</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>dev.ardea.desktop.dev</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>Ardea Dev</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>0.1.0-dev</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>LSApplicationCategoryType</key>
  <string>public.app-category.productivity</string>
  <key>LSMinimumSystemVersion</key>
  <string>12.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
PLIST

# Generate AppIcon.icns from assets/icon.png (fallback: qlmanage on assets/brand/ardea.svg).
PNG_1024="$ROOT_DIR/assets/icon.png"
ICON_WORK="$TMP_STAGE/icon"
ICONSET="$ICON_WORK/AppIcon.iconset"
mkdir -p "$ICON_WORK" "$ICONSET"
if [[ ! -f "$PNG_1024" ]] && [[ -f "$ROOT_DIR/assets/brand/ardea.svg" ]] && command -v qlmanage >/dev/null 2>&1; then
  qlmanage -t -s 1024 -o "$ICON_WORK" "$ROOT_DIR/assets/brand/ardea.svg" >/dev/null 2>&1 || true
  PNG_1024="$ICON_WORK/ardea.svg.png"
fi

if [[ -f "$PNG_1024" ]] && command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
  for sz in 16 32 128 256 512; do
    sips -z "$sz" "$sz" "$PNG_1024" --out "$ICONSET/icon_${sz}x${sz}.png" >/dev/null 2>&1 || true
    sz2=$((sz * 2))
    sips -z "$sz2" "$sz2" "$PNG_1024" --out "$ICONSET/icon_${sz}x${sz}@2x.png" >/dev/null 2>&1 || true
  done
  iconutil -c icns "$ICONSET" -o "$BUNDLE_TMP/Contents/Resources/AppIcon.icns" >/dev/null 2>&1 || true
fi

rm -rf "$APP_DIR"
mv "$BUNDLE_TMP" "$APP_DIR"
codesign --force --deep --sign - "$APP_DIR" >/dev/null 2>&1 || true

LSREG="/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
if [[ -x "$LSREG" ]]; then
  "$LSREG" -f "$APP_DIR" >/dev/null 2>&1 || true
fi

mkdir -p "$HOME/.local/bin"
ln -sf "$ROOT_DIR/bin/ardea" "$HOME/.local/bin/ardea"

echo "==> Installed:"
echo "  App: $APP_DIR (default library: $DEFAULT_LIB)"
echo "  CLI: $HOME/.local/bin/ardea -> $ROOT_DIR/bin/ardea"
echo "  Launch via Spotlight ('Ardea Dev') or: open -a \"$APP_DIR\""
