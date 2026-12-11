#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$script_dir"

case "$(uname -m)" in
  aarch64|arm64)
    arch=arm64
    expected=4e56246817a1155fb275972d17dff9bd1a8a4ad2aad5aaa09b6a0b9fc7c812d6
    ;;
  x86_64|amd64)
    arch=amd64
    expected=69fa671d5438e4f54a50128228cf8c901611fea0ef5b25ad33f8514d8d24fe13
    ;;
  *)
    printf 'Unsupported architecture: %s\n' "$(uname -m)" >&2
    exit 1
    ;;
esac

version=v1.28.2
archive="anubis-1.28.2-linux-$arch.tar.gz"
cache_dir="$script_dir/.cache/$version/$arch"
binary="$cache_dir/anubis-1.28.2-linux-$arch/bin/anubis"

if [ ! -x "$binary" ]; then
  mkdir -p "$cache_dir"
  curl -L --retry 3 --fail --silent --show-error \
    "https://github.com/TecharoHQ/anubis/releases/download/$version/$archive" \
    -o "$cache_dir/$archive"
  actual=$(sha256sum "$cache_dir/$archive" | cut -d' ' -f1)
  if [ "$actual" != "$expected" ]; then
    printf 'Checksum mismatch for %s\n' "$archive" >&2
    exit 1
  fi
  tar -xzf "$cache_dir/$archive" -C "$cache_dir"
fi

printf '%s\n' "$binary"
