#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$script_dir"

version=v1.28.2
binary=$("$script_dir/install-native.sh")

if [ ! -f "$script_dir/.env" ]; then
  cp "$script_dir/.env.example" "$script_dir/.env"
fi

. "$script_dir/.env"
export BIND="${ANUBIS_BIND:-127.0.0.1:8923}"
export TARGET="${FARMHOME_TARGET:-http://127.0.0.1:18091}"
export POLICY_FNAME="$script_dir/botPolicies.yaml"
export DIFFICULTY="${ANUBIS_DIFFICULTY:-4}"
export COOKIE_SECURE="${ANUBIS_COOKIE_SECURE:-false}"
export COOKIE_SAME_SITE="${ANUBIS_COOKIE_SAME_SITE:-Lax}"
export COOKIE_EXPIRATION_TIME="${ANUBIS_COOKIE_EXPIRATION_TIME:-168h}"
export COOKIE_PARTITIONED="${ANUBIS_COOKIE_PARTITIONED:-false}"
export METRICS_BIND="${ANUBIS_METRICS_BIND:-127.0.0.1:9090}"
export SLOG_LEVEL="${ANUBIS_LOG_LEVEL:-INFO}"
export USE_REMOTE_ADDRESS=false
export CUSTOM_REAL_IP_HEADER=X-FarmHome-Client-IP
export SERVE_ROBOTS_TXT=true
export REDIRECT_DOMAINS="${ANUBIS_REDIRECT_DOMAINS:-}"
if [ -n "${ED25519_PRIVATE_KEY_HEX:-}" ]; then
  export ED25519_PRIVATE_KEY_HEX
fi

printf 'Anubis %s: http://%s\n' "$version" "$BIND"
exec "$binary"
