#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

out=$(realpath -m "${1:-output/linux}")
mkdir -p "$out"
version=$(tr -d '\r' <package.json | sed -n 's/^  "version": "\([^"]*\)",$/\1/p')
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Expected a stable version in package.json." >&2; exit 1; }
arch=$(dpkg --print-architecture)
[[ $(go env GOARCH) == "$arch" && $(go env GOOS) == linux ]] || { echo "Use a native Linux Go toolchain." >&2; exit 1; }
base="compile-linux-$arch-$version"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

go build -trimpath -ldflags="-s -w -X compile-sidecar/internal/dist.AppVersion=$version" -o "$out/compile" .
install -Dm755 "$out/compile" "$stage/usr/bin/compile"
install -Dm644 build/icon.png "$stage/usr/share/icons/hicolor/512x512/apps/compile.png"
install -d "$stage/DEBIAN" "$stage/usr/share/applications"
cat >"$stage/DEBIAN/control" <<EOF
Package: compile-editor
Version: $version
Section: devel
Priority: optional
Architecture: $arch
Maintainer: Compile Editor <noreply@users.noreply.github.com>
Depends: libgtk-4-1, libwebkitgtk-6.0-4, ca-certificates
Description: Wails desktop code editor
EOF
cat >"$stage/usr/share/applications/com.compile.editor.desktop" <<'EOF'
[Desktop Entry]
Name=comπle Editor
Comment=Wails desktop code editor
Exec=compile %u
Icon=compile
Terminal=false
Type=Application
Categories=Development;IDE;
MimeType=x-scheme-handler/comiple;
EOF
dpkg-deb --root-owner-group --build "$stage" "$out/$base.deb"
tar -czf "$out/$base.tar.gz" -C "$out" compile
