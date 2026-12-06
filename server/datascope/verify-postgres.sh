#!/usr/bin/env bash
set -euo pipefail

# Verify the CLI on a disposable PostgreSQL with no ports, mounts, or external
# network. Never use an existing application database or its configuration.
repo=$(cd "$(dirname "$0")/../.." && pwd -P)
mkdir -p "$repo/workspace"
parent=$(realpath -e "$repo/workspace")
test "$parent" = "$repo/workspace"
scratch=$(mktemp -d "$parent/datascope-pg.XXXXXX")
fixture=
cleanup() {
  if [ -n "$fixture" ] && [ "$(docker inspect --format '{{index .Config.Labels "com.mit.assets.fixture"}}' "$fixture" 2>/dev/null)" = organization-v1 ]; then
    docker stop --time 5 "$fixture" >/dev/null
  fi
  if [[ "$scratch" == "$parent"/datascope-pg.* ]] && [ "$(realpath -e "$scratch")" = "$scratch" ]; then
    rm -rf -- "${scratch:?}"
  fi
}
trap cleanup EXIT

image=${MAA_DATASCOPE_TEST_IMAGE:-postgres:18}
(
  cd "$repo/server"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$scratch/datascope.test" ./datascope
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags timetzdata -trimpath -o "$scratch/maa-server" .
)
fixture=$(docker run --rm -d --platform linux/amd64 --network none --user postgres \
  --tmpfs /tmp:rw,mode=1777,size=512m --label com.mit.assets.fixture=organization-v1 \
  --entrypoint /bin/sh "$image" -ec 'initdb --no-sync -D /tmp/pg -A trust -U maa_fixture >/tmp/init; exec postgres -D /tmp/pg -c listen_addresses=127.0.0.1 -c unix_socket_directories=/tmp')
for attempt in $(seq 1 15); do
  if docker exec "$fixture" pg_isready -q -h 127.0.0.1 -U maa_fixture -d postgres 2>/dev/null; then break; fi
  if ! docker inspect --format '{{.State.Running}}' "$fixture" >/dev/null 2>&1; then
    printf 'Isolated PostgreSQL exited before becoming ready\n' >&2
    exit 1
  fi
  sleep 1
done
docker exec "$fixture" pg_isready -h 127.0.0.1 -U maa_fixture -d postgres
docker exec "$fixture" createdb -h 127.0.0.1 -U maa_fixture maa_datascope_test
# /tmp is a non-executable tmpfs. Copy executables to the fixture's private
# writable layer and run them as its non-root postgres user.
docker exec -u 0 "$fixture" mkdir /maa-verify
for executable in datascope.test maa-server; do
  docker exec -u 0 -i "$fixture" sh -ec 'dd status=none of="/maa-verify/$1"; chmod 755 "/maa-verify/$1"' sh "$executable" < "$scratch/$executable"
done
docker exec -e MAA_DATASCOPE_TEST_DSN='postgresql://maa_fixture@127.0.0.1/maa_datascope_test?sslmode=disable' \
  "$fixture" /maa-verify/datascope.test -test.v

docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz);
CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
INSERT INTO sys_users VALUES (1, NULL);
INSERT INTO sys_authorities VALUES (888, NULL);
SQL
docker exec -i "$fixture" sh -ec 'umask 077; dd status=none of=/tmp/fixture.yaml' <<'YAML'
system:
  db-type: pgsql
pgsql:
  path: 127.0.0.1
  port: '5432'
  db-name: maa_datascope_test
  username: maa_fixture
  config: sslmode=disable
YAML
plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope --config /tmp/fixture.yaml)
printf '%s\n' "$plan" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["schema"]=="unprepared" and r["users"]["unassigned"]==1; print("Built CLI plan: verified")'
result=$(docker exec "$fixture" /maa-verify/maa-server data-scope bootstrap --config /tmp/fixture.yaml --expect-db maa_datascope_test --confirm-bootstrap)
printf '%s\n' "$result" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["usersAssigned"]==1 and r["report"]["schema"]=="ready"; print("Built CLI bootstrap: verified in disposable fixture")'
