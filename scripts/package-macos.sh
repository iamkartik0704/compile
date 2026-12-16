#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

[[ $(uname -s) == Darwin ]] || { echo "Build this app bundle on macOS with Xcode." >&2; exit 1; }
xcrun --find clang >/dev/null
arch=$(go env GOARCH)
case "$(uname -m):$arch" in
  arm64:arm64|x86_64:amd64) ;;
  *) echo "Use a native Go toolchain matching the host architecture." >&2; exit 1 ;;
esac
version=$(node -p 'require("./package.json").version')
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]

out="$PWD/output/macos-$arch"
app="$out/Compile.app"
contents="$app/Contents"
plist="$contents/Info.plist"
zip="$out/compile-macos-$arch-$version.zip"
iconset=$(mktemp -d)
trap 'rm -rf "$iconset"' EXIT
mkdir -p "$contents/MacOS" "$contents/Resources" "$iconset/Compile.iconset"

export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0
go build -trimpath -ldflags="-s -w -X compile-sidecar/internal/dist.AppVersion=$version" -o "$contents/MacOS/compile" .
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" build/icon.png --out "$iconset/Compile.iconset/icon_${size}x${size}.png" >/dev/null
  sips -z "$((2*size))" "$((2*size))" build/icon.png --out "$iconset/Compile.iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$iconset/Compile.iconset" -o "$contents/Resources/Compile.icns"

cat >"$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Compile</string>
  <key>CFBundleDisplayName</key><string>comπle Editor</string>
  <key>CFBundleIdentifier</key><string>com.compile.editor</string>
  <key>CFBundleExecutable</key><string>compile</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleIconFile</key><string>Compile.icns</string>
  <key>CFBundleShortVersionString</key><string>$version</string>
  <key>CFBundleVersion</key><string>$version</string>
  <key>LSMinimumSystemVersion</key><string>$MACOSX_DEPLOYMENT_TARGET</string>
  <key>NSHighResolutionCapable</key><true/>
  <key>CFBundleURLTypes</key><array><dict>
    <key>CFBundleURLName</key><string>com.compile.editor.oauth</string>
    <key>CFBundleURLSchemes</key><array><string>comiple</string></array>
    <key>CFBundleTypeRole</key><string>Viewer</string>
  </dict></array>
</dict></plist>
EOF
plutil -lint "$plist"
lipo "$contents/MacOS/compile" -verify_arch "$(uname -m)"

if [[ ${COMPILE_REQUIRE_MAC_SIGNING:-0} == 1 ]]; then
  : "${MAC_SIGNING_IDENTITY:?Expected a Developer ID Application identity}"
  : "${MAC_NOTARY_PROFILE:?Expected a notarytool keychain profile}"
fi
if [[ -n ${MAC_SIGNING_IDENTITY:-} ]]; then
  : "${MAC_NOTARY_PROFILE:?Expected a notarytool keychain profile}"
  codesign --force --sign "$MAC_SIGNING_IDENTITY" --options runtime --timestamp "$app"
  ditto -c -k --keepParent "$app" "$iconset/notarize.zip"
  xcrun notarytool submit "$iconset/notarize.zip" --keychain-profile "$MAC_NOTARY_PROFILE" --wait
  xcrun stapler staple "$app"
  xcrun stapler validate "$app"
  spctl --assess --type execute "$app"
else
  codesign --force --sign - "$app"
fi
codesign --verify --strict --verbose "$app"

rm -f "$zip"
ditto -c -k --keepParent "$app" "$zip"
