#!/usr/bin/env bash
set -euo pipefail

password_file=${COMPILE_VNC_PASSWORD_FILE:-/run/secrets/vnc_password}
if [[ ! -s "$password_file" || ! -r "$password_file" ]]; then
  echo 'A readable x11vnc password file is required.' >&2
  exit 1
fi

if [[ -z "${DBUS_SESSION_BUS_ADDRESS:-}" ]]; then
  exec dbus-run-session -- "$0" "$@"
fi

# Docker Desktop's default profile can block the WebKit subprocess namespace.
# This opt-in uses the outer container boundary for the local desktop session.
if [[ ${COMPILE_CONTAINER_WEBKIT_FALLBACK:-0} == 1 ]]; then
  export WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1
fi

umask 077
mkdir -m 700 "$(dirname "$XAUTHORITY")"
mkdir -p -m 1777 /tmp/.X11-unix
touch "$XAUTHORITY"
xauth add "$DISPLAY" . "$(mcookie)"
cleanup() {
  local pid
  for pid in $(jobs -pr); do
    kill "$pid" 2>/dev/null || true
  done
  rm -f "$XAUTHORITY"
}
trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT

Xvfb "$DISPLAY" -screen 0 "${SCREEN_GEOMETRY:-1440x900x24}" \
  -auth "$XAUTHORITY" -nolisten tcp &
for attempt in $(seq 1 50); do
  if xdpyinfo >/dev/null 2>&1; then break; fi
  sleep 0.1
done
xdpyinfo >/dev/null
openbox &
x11vnc -display "$DISPLAY" -auth "$XAUTHORITY" -localhost -rfbport 5900 \
  -rfbauth "$password_file" -forever -shared -noxdamage -quiet &
websockify --web /usr/share/novnc 6080 127.0.0.1:5900 &
compile "$@" &
wait -n
