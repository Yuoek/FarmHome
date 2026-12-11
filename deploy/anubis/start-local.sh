#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$script_dir"

if [ ! -f .env ]; then
  cp .env.example .env
fi

if docker info >/dev/null 2>&1; then
  if docker compose version >/dev/null 2>&1; then
    docker compose --env-file .env -f compose.yaml up -d --pull always
  elif command -v docker-compose >/dev/null 2>&1; then
    docker-compose --env-file .env -f compose.yaml up -d --pull always
  else
    printf '%s\n' 'Docker is available but Compose is missing; using native launcher.' >&2
    exec "$script_dir/start-native.sh"
  fi
  printf '%s\n' 'Anubis: http://127.0.0.1:8923'
  printf '%s\n' 'Metrics: http://127.0.0.1:9090/metrics'
  exit 0
fi

printf '%s\n' 'Docker daemon is unavailable; using the pinned native release.' >&2
exec "$script_dir/start-native.sh"
