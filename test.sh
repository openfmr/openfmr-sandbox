#!/bin/sh
# Runs the tests against a temporary PostgreSQL in Docker.
set -eu
cd "$(dirname "$0")"
name="openfmr-sandbox-test-$$"
docker run -d --rm --name "$name" -e POSTGRES_PASSWORD=test -p 127.0.0.1::5432 postgres:18-alpine >/dev/null
trap 'docker rm -fv "$name" >/dev/null 2>&1' EXIT INT TERM
until docker exec "$name" pg_isready -q -U postgres -h 127.0.0.1; do sleep 1; done
SANDBOX_TEST_ADMIN_URL="postgres://postgres:test@$(docker port "$name" 5432/tcp | head -n 1)/postgres" go test -count=1 "$@" ./...
