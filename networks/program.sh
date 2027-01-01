#!/usr/bin/env bash
# Builds messages-standby for Android as libmbridge.so: a program of its own, named and packed like a native library,
# since Android runs a program only from where it unpacks an installed app's libraries (docs/DESKTOP.md, On a phone).
#
#   ./program.sh <out folder> [arm64-v8a] [x86_64]
#
# Needs what libsignal.sh needs and its library for each ABI built before, Go, and ANDROID_NDK_HOME (NDK 27). Writes
# <out>/<abi>/libmbridge.so and <out>/SHA256SUMS.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=$1
shift
[ $# -gt 0 ] || set -- arm64-v8a
mkdir -p "$out"
out=$(cd "$out" && pwd)
tc=$(echo "$ANDROID_NDK_HOME"/toolchains/llvm/prebuilt/*/bin)
cd "$here"
for abi in "$@"; do
    case "$abi" in
        arm64-v8a) arch=arm64 target=aarch64-linux-android ;;
        x86_64) arch=amd64 target=x86_64-linux-android ;;
        *) echo "unknown ABI $abi" >&2; exit 2 ;;
    esac
    mkdir -p "$out/$abi"
    # -trimpath and -s -w keep build paths and symbols out. 16384: phones with 16 KB memory pages refuse less.
    GOOS=android GOARCH=$arch CGO_ENABLED=1 CC="$tc/clang --target=${target}29" CXX="$tc/clang++ --target=${target}29" \
        go build -buildmode=pie -trimpath -ldflags "-s -w -linkmode=external -extldflags=-Wl,-z,max-page-size=16384" \
        -o "$out/$abi/libmbridge.so" ./cmd/messages-standby
done
cd "$out"
sha256sum */libmbridge.so > SHA256SUMS
cat SHA256SUMS
