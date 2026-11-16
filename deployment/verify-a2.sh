#!/usr/bin/env bash
# Real PostgreSQL + an in-process fake OneBot. No QQ login or model calls.
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
[[ "$#" == 0 ]] || { echo 'Usage: bash deployment/verify-a2.sh' >&2; exit 1; }
endpoint=$(docker context inspect --format '{{.Endpoints.docker.Host}}')
case "${DOCKER_HOST:-$endpoint}" in unix://*|npipe://*) ;; *) echo 'Use a local Docker daemon.' >&2; exit 1;; esac
mkdir -p .cache
dir=$(mktemp -d .cache/a2verify.XXXXXX)
suffix=${dir##*.}
unset LUNARVOW_DB_PASSWORD LUNARVOW_POSTGRES_ADMIN_PASSWORD LUNARVOW_ADMIN_PASSWORD LUNARVOW_NAPCAT_WEBUI_TOKEN
export MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*' GOTOOLCHAIN=local
project=a2verify-${suffix,,}
override="$dir/ports.yaml"
cat > "$override" <<YAML
services:
  bot:
    env_file: !override ["$dir/test.env"]
  postgres:
    networks: [database, test_host]
    ports:
      - "127.0.0.1:0:5432"
networks:
  test_host: {}
YAML
compose=(docker compose --env-file "$dir/test.env" --project-name "$project" -f docker-compose.yml -f "$override")
cleanup() {
  "${compose[@]}" down --volumes --remove-orphans >/dev/null || true
  rm -f -- "$dir/test.env" "$override"
  rmdir -- "$dir"
}
trap cleanup EXIT
umask 077
test_password() { openssl rand -hex 32 | tr -d '\r\n'; }
LUNARVOW_TEST_DB_PASSWORD=$(test_password)
export LUNARVOW_TEST_DB_PASSWORD
{
  printf 'LUNARVOW_DB_PASSWORD=%s\n' "$LUNARVOW_TEST_DB_PASSWORD"
  for name in POSTGRES_ADMIN_PASSWORD ADMIN_PASSWORD NAPCAT_WEBUI_TOKEN; do
    value=$(test_password)
    printf 'LUNARVOW_%s=%s\n' "$name" "$value"
  done
} > "$dir/test.env"
"${compose[@]}" up -d --wait --wait-timeout 60 postgres
address=$("${compose[@]}" port postgres 5432)
[[ "$address" =~ ^127\.0\.0\.1:[0-9]+$ ]]
export LUNARVOW_TEST_DB_PORT=${address##*:}
# Keep caches inside this workspace in restricted desktop environments.
export GOCACHE="$PWD/.cache/go-build"
case "${OSTYPE:-}" in
  msys*|cygwin*)
    export GOCACHE="$(cygpath -m "$GOCACHE")"
    ;;
esac
go test -count=1 -tags=integration -timeout=90s -v ./internal/qqruntime
