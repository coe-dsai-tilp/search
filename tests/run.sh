#!/bin/sh
# Runs the tests on a throwaway PostgreSQL with pgdb's search migrations.
# Needs go, dbmate, and PostgreSQL with pgvector (0.8 or later) on the PATH.
# PGDB_SRC is a checkout of pgdb, by default the folder next to this one.
set -eu
cd "$(dirname "$0")/.."
PGDB_SRC=${PGDB_SRC:-../pgdb}
[ -d "$PGDB_SRC/src/search/migrations" ] || { echo "PGDB_SRC is not a checkout of pgdb" >&2; exit 1; }

dir=$(mktemp -d)
trap 'pg_ctl -D "$dir/data" -m immediate stop >/dev/null 2>&1 || true; rm -rf "$dir"' EXIT
initdb -D "$dir/data" -U postgres -A trust >/dev/null
port=${PGPORT_TEST:-55433}
pg_ctl -D "$dir/data" -o "-p $port -k $dir -c listen_addresses=127.0.0.1" -l "$dir/log" -w start >/dev/null
db=127.0.0.1:$port/search
psql -qX "postgres://postgres@127.0.0.1:$port/postgres" -c 'CREATE DATABASE search'
dbmate --url "postgres://postgres@$db?sslmode=disable" -d "$PGDB_SRC/src/search/migrations" --no-dump-schema up >"$dir/up" 2>&1 || { cat "$dir/up" >&2; exit 1; }
psql -qX "postgres://postgres@$db" -v ON_ERROR_STOP=1 \
  -c 'CREATE ROLE test_worker LOGIN IN ROLE search_worker' -c 'CREATE ROLE test_app LOGIN IN ROLE search_app'

TEST_WORKER_URL="postgres://test_worker@$db" TEST_APP_URL="postgres://test_app@$db" go test -count=1 ./...
