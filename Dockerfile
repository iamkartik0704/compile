FROM node:26-trixie-slim@sha256:d1bc497dd8ceb2b022365a924f667bca16d1cfe64079911ede70f426a8346818 AS frontend
WORKDIR /src
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --ignore-scripts
COPY vite.wails.config.mjs ./
COPY src/renderer/ src/renderer/
COPY public/ public/
ARG SUPABASE_PUBLIC_URL
ARG SUPABASE_PUBLISHABLE_VALUE
ARG VITE_COMPILE_AI_CREDITS=false
RUN VITE_SUPABASE_URL="$SUPABASE_PUBLIC_URL" VITE_SUPABASE_ANON_KEY="$SUPABASE_PUBLISHABLE_VALUE" \
    VITE_COMPILE_AI_CREDITS="$VITE_COMPILE_AI_CREDITS" npm run build

FROM golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS linux-build
ENV CGO_ENABLED=1 GOTOOLCHAIN=local
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download && go mod verify
COPY main.go package.json ./
COPY cmd/ cmd/
COPY internal/ internal/
COPY scripts/package-linux.sh scripts/package-linux.sh
COPY build/icon.png build/icon.png
COPY --from=frontend /src/dist-wails dist-wails
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go test ./... && go vet ./... && bash scripts/package-linux.sh /artifacts

FROM scratch AS artifacts
COPY --from=linux-build /artifacts/ /

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS runtime
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libgtk-4-1 libwebkitgtk-6.0-4 libgl1-mesa-dri ca-certificates curl \
      dbus-x11 fonts-dejavu git openssh-client openbox novnc procps \
      tini websockify x11vnc xvfb xauth x11-utils \
      build-essential gdb clangd python-is-python3 python3 python3-debugpy python3-venv default-jdk-headless \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --uid 1000 --user-group --create-home --shell /bin/bash ide \
 && install -d -o ide -g ide /home/ide/workspace /home/ide/.config /home/ide/.cache \
 && ln -s /usr/share/novnc/vnc.html /usr/share/novnc/index.html
COPY --from=frontend /usr/local/bin/node /usr/local/bin/node
COPY --from=linux-build /artifacts/compile /usr/local/bin/compile
COPY --chmod=755 docker/entrypoint.sh /usr/local/bin/compile-entrypoint
COPY --chmod=755 docker/healthcheck.sh /usr/local/bin/compile-healthcheck
COPY docker/openbox-rc.xml /etc/xdg/openbox/rc.xml
ENV HOME=/home/ide DISPLAY=:99 LANG=C.UTF-8 XAUTHORITY=/tmp/compile-x11/authority GDK_BACKEND=x11 GSK_RENDERER=cairo \
    LIBGL_ALWAYS_SOFTWARE=1 COMPILE_DISABLE_AUTO_UPDATE=1
WORKDIR /home/ide/workspace
USER 1000:1000
EXPOSE 6080
HEALTHCHECK --interval=5s --timeout=3s --start-period=45s --retries=4 \
  CMD ["/usr/local/bin/compile-healthcheck"]
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/compile-entrypoint"]
