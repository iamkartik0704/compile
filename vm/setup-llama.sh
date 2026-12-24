#!/usr/bin/env bash
set -euo pipefail
umask 022

tag=v1.2.0
commit=7b923e60af99239b876f33c192b736623ab573cf
root=/opt/compile-llama
release="$root/releases/$commit"
model_dir=/var/lib/compile-llama/models
model=qwen2.5-coder-7b-instruct-q4_k_m.gguf
model_revision=13fb94bfda8c8cf22497dc57b78f391a9acb426a
model_sha256=509287f78cb4d4cf6b3843734733b914b2c158e43e22a7f4bf5e963800894d3c

if [[ $EUID -ne 0 ]]; then echo "Run this script with sudo." >&2; exit 1; fi
if [[ $(uname -m) != x86_64 || ! -x /usr/bin/apt-get ]]; then
  echo "Use a Debian or Ubuntu x86_64 VM." >&2
  exit 1
fi

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends \
  build-essential ca-certificates cmake curl git libopenblas-dev ninja-build pkg-config
if ! id compile-llama >/dev/null 2>&1; then
  useradd --system --user-group --home-dir /var/lib/compile-llama --shell /usr/sbin/nologin compile-llama
fi
install -d -m 0755 "$root/releases" "$model_dir"

# Serialize setup and publish only complete downloads and builds.
exec 9>"$root/setup.lock"
flock 9
work=$(mktemp -d "$root/.setup.XXXXXXXX")
partial=
cleanup() {
  rm -rf -- "$work"
  if [[ -n $partial ]]; then rm -f -- "$partial"; fi
}
trap cleanup EXIT

check_model() {
  printf '%s  %s\n' "$model_sha256" "$1" | sha256sum --check --status
}
if [[ -e $model_dir/$model ]]; then
  check_model "$model_dir/$model" || {
    echo "Existing model failed SHA-256 verification. Move it aside and rerun setup." >&2
    exit 1
  }
else
  partial=$(mktemp "$model_dir/.download.XXXXXXXX")
  curl --fail --location --proto '=https' --proto-redir '=https' --retry 4 \
    --connect-timeout 15 --output "$partial" \
    "https://huggingface.co/Qwen/Qwen2.5-Coder-7B-Instruct-GGUF/resolve/$model_revision/$model"
  check_model "$partial" || { echo "Model SHA-256 verification failed." >&2; exit 1; }
  chmod 0644 "$partial"
  mv -T -- "$partial" "$model_dir/$model"
  partial=
fi

if [[ ! -x $release/bin/llama-server ]]; then
  git clone --depth 1 --branch "$tag" https://github.com/ggml-org/llama.cpp.git "$work/source"
  [[ $(git -C "$work/source" rev-parse HEAD) == "$commit" ]] || {
    echo "llama.cpp tag does not resolve to the pinned commit." >&2
    exit 1
  }
  # Tune for the actual EPYC generation and exposed AVX features. Rebuild on a different CPU.
  cmake -S "$work/source" -B "$work/build" -G Ninja \
    -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF -DLLAMA_BUILD_SERVER=ON \
    -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_OPENSSL=OFF \
    -DGGML_NATIVE=ON -DGGML_OPENMP=ON -DGGML_BLAS=ON -DGGML_BLAS_VENDOR=OpenBLAS
  cmake --build "$work/build" --target llama-server --parallel "$(nproc)"
  install -Dm0755 "$work/build/bin/llama-server" "$work/release/bin/llama-server"
  "$work/release/bin/llama-server" --version
  mv -T -- "$work/release" "$release"
fi

ln -s "$release" "$work/current"
mv -Tf -- "$work/current" "$root/current"
printf 'Ready: %s and verified %s\n' "$root/current/bin/llama-server" "$model_dir/$model"
