#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

[[ $(uname -s) == Darwin ]] || { echo "Run this check on macOS." >&2; exit 1; }
native_arch=$(uname -m)
case "$native_arch" in
  arm64) package_arch=arm64 ;;
  x86_64) package_arch=amd64 ;;
  *) echo "Unsupported macOS architecture: $native_arch" >&2; exit 1 ;;
esac
version=$(node -p 'require("./package.json").version')
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
archive="output/macos-$package_arch/compile-macos-$package_arch-$version.zip"
test -f "$archive"

install_dir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/compile-install.XXXXXX")
pid=''
cleanup() {
  if [[ -n $pid ]]; then
    kill "$pid" 2>/dev/null || true
  fi
  rm -rf -- "$install_dir"
}
trap cleanup EXIT

ditto -x -k "$archive" "$install_dir"
app="$install_dir/Compile.app"
plist="$app/Contents/Info.plist"
binary="$app/Contents/MacOS/compile"
test -x "$binary"
plutil -lint "$plist"
test "$(plutil -extract CFBundleIdentifier raw -o - "$plist")" = com.compile.editor
test "$(plutil -extract CFBundleExecutable raw -o - "$plist")" = compile
test "$(plutil -extract CFBundleShortVersionString raw -o - "$plist")" = "$version"
test "$(lipo -archs "$binary")" = "$native_arch"
codesign --verify --strict --verbose=2 "$app"
codesign -dv --verbose=4 "$app" 2>&1 | grep -Fx 'Signature=adhoc'

open -n "$app"
for ((attempt = 0; attempt < 30; attempt++)); do
  # Match the executable in this extracted bundle, even if another Compile is running.
  for candidate in $(pgrep -f 'Compile\.app/Contents/MacOS/compile' || true); do
    command_line=$(ps -ww -p "$candidate" -o command=) || continue
    if [[ $command_line == "$binary" || $command_line == "$binary "* ]]; then
      pid=$candidate
      break 2
    fi
  done
  sleep 1
done
if [[ -z $pid ]]; then
  echo "The extracted app did not start." >&2
  exit 1
fi
sleep 10
if ! kill -0 "$pid" 2>/dev/null; then
  echo "The extracted app exited during the startup check." >&2
  exit 1
fi
echo "Installed and launched Compile $version ($native_arch) on macOS $(sw_vers -productVersion)."
