#!/usr/bin/env bash
set -euo pipefail

image=${1:?usage: bash docker/smoke-test.sh IMAGE [TIMEOUT]}
timeout=${2:-90}
name="compile-wails-smoke-$$-$RANDOM"
cleanup() {
  local status=$?
  if (( status != 0 )); then docker logs "$name" 2>&1 || true; fi
  docker rm -f "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker run -d --name "$name" --read-only --cap-drop ALL \
  --security-opt no-new-privileges:true --pids-limit 512 --memory 3g --shm-size 512m \
  -e COMPILE_CONTAINER_WEBKIT_FALLBACK=1 \
  --tmpfs '/tmp:rw,nosuid,nodev,size=512m,mode=1777' \
  --tmpfs '/home/ide/.config:rw,nosuid,nodev,uid=1000,gid=1000,mode=0700' \
  --tmpfs '/home/ide/.cache:rw,nosuid,nodev,uid=1000,gid=1000,mode=0700' \
  -p 127.0.0.1::6080 --entrypoint /usr/bin/tini "$image" -- bash -ec '
    umask 077
    export COMPILE_VNC_PASSWORD_FILE=/tmp/vnc.passwd
    x11vnc -storepasswd "$(mcookie)" "$COMPILE_VNC_PASSWORD_FILE"
    exec /usr/local/bin/compile-entrypoint
  ' >/dev/null

deadline=$((SECONDS + timeout))
until [[ $(docker inspect -f '{{.State.Health.Status}}' "$name") == healthy ]]; do
  if [[ $(docker inspect -f '{{.State.Status}}' "$name") != running ]] || (( SECONDS >= deadline )); then
    docker inspect -f '{{json .State}}' "$name" >&2
    exit 1
  fi
  sleep 2
done

port=$(docker port "$name" 6080/tcp | sed 's/.*://')
curl -fsS "http://127.0.0.1:$port/vnc.html" >/dev/null
docker exec -i "$name" python3 - <<'PYTHON'
import socket

with socket.create_connection(("127.0.0.1", 5900), timeout=3) as connection:
    with connection.makefile("rb") as server:
        banner = server.read(12)
        if banner != b"RFB 003.008\n":
            raise SystemExit(f"Unexpected VNC protocol: {banner!r}")
        connection.sendall(banner)
        count = server.read(1)
        methods = server.read(count[0]) if count else b""
        if 2 not in methods or 1 in methods:
            raise SystemExit("VNC must require authentication")
PYTHON
docker exec "$name" bash -ec '[[ $(id -u) == 1000 ]]; git --version; node --version; clangd --version; python -c "import debugpy"; javac -version'
echo "Wails window and noVNC are healthy at loopback port $port"
