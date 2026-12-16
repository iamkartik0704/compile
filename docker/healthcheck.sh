#!/usr/bin/env bash
set -euo pipefail

if ! curl -fsS http://127.0.0.1:6080/vnc.html >/dev/null; then
  echo 'noVNC has not started' >&2
  exit 1
fi

pid=$(pgrep -xo compile)
windows=$(xprop -root _NET_CLIENT_LIST | grep -oE '0x[[:xdigit:]]+' || true)
for window in $windows; do
  if xprop -id "$window" _NET_WM_PID | grep -Eq "= $pid$"; then
    exit 0
  fi
done
echo 'Compile has no managed desktop window' >&2
exit 1
