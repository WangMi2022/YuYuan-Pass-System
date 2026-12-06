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
CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL DEFAULT 1);
CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
CREATE TABLE work_schedules (id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz, title text);
CREATE TABLE work_schedule_notifications (id bigint PRIMARY KEY, schedule_id bigint, user_id bigint, deleted_at timestamptz, content text);
INSERT INTO sys_users (id) VALUES (1);
INSERT INTO sys_authorities VALUES (888, NULL);
INSERT INTO work_schedules VALUES (10, 1, NULL, 'synthetic schedule title');
INSERT INTO work_schedule_notifications VALUES (20, 10, 1, NULL, 'synthetic reminder content');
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
printf '%s\n' "$plan" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["schema"]=="unprepared" and r["users"]["unassigned"]==1 and "schedule" not in r; print("Built CLI plan: verified")'
schedule_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/fixture.yaml --module schedule)
printf '%s\n' "$schedule_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)
counts = {"total": 1, "softDeleted": 0, "verified": 0, "ownerIssues": {"organization_unverified": 1}}
assert report["schema"] == "unprepared"
assert report["schedule"] == {"schema": "available", "tenantSchema": "unprepared", "schedules": counts, "notifications": dict(counts, parentIssues={})}, report
print("Built CLI schedule plan: legacy owners stay unverified")'
result=$(docker exec "$fixture" /maa-verify/maa-server data-scope bootstrap --config /tmp/fixture.yaml --expect-db maa_datascope_test --confirm-bootstrap)
printf '%s\n' "$result" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["usersAssigned"]==1 and r["report"]["schema"]=="ready"; print("Built CLI bootstrap: verified in disposable fixture")'
ready_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/fixture.yaml --module schedule)
printf '%s\n' "$ready_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)
counts = {"total": 1, "softDeleted": 0, "verified": 1, "ownerIssues": {}}
assert report["schema"] == "ready"
assert report["schedule"] == {"schema": "available", "tenantSchema": "unprepared", "schedules": counts, "notifications": dict(counts, parentIssues={})}, report
print("Built CLI schedule plan: exact user and verified primary relationship")'

docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
INSERT INTO sys_users (id, enable, deleted_at) VALUES
    (2, 1, NULL), (3, 2, NULL), (4, 1, CURRENT_TIMESTAMP),
    (5, 1, NULL), (6, 1, NULL), (7, 1, NULL), (8, 1, NULL);
INSERT INTO sys_departments (tenant_id, parent_id, code, name, path, status)
    SELECT tenant_id, id, 'disabled-child', 'synthetic department', '/' || id || '/', 'disabled'
    FROM sys_departments WHERE code = 'root';
UPDATE sys_users u SET tenant_id = d.tenant_id, primary_department_id = d.id
    FROM sys_departments d WHERE (u.id IN (2, 6, 7) AND d.code = 'root') OR (u.id = 8 AND d.code = 'disabled-child');
INSERT INTO sys_user_departments (tenant_id, user_id, department_id, is_primary)
    SELECT tenant_id, id, primary_department_id, true FROM sys_users WHERE id IN (2, 8)
    UNION ALL SELECT tenant_id, 7, id, true FROM sys_departments WHERE code = 'disabled-child';
INSERT INTO work_schedules (id, user_id, deleted_at) VALUES
    (11, 0, NULL), (12, NULL, NULL), (13, -1, NULL), (14, 999, NULL),
    (15, 4, NULL), (16, 3, NULL), (17, 5, NULL), (18, 6, NULL), (19, 7, NULL),
    (21, 8, NULL), (22, 2, NULL), (23, 0, CURRENT_TIMESTAMP);
INSERT INTO work_schedule_notifications (id, schedule_id, user_id, deleted_at) VALUES
    (30, 10, 2, NULL), (31, 404, 1, NULL), (32, 23, 1, NULL),
    (33, 0, 1, NULL), (34, NULL, 1, NULL), (35, 10, 999, NULL),
    (36, 16, 3, NULL), (37, 10, NULL, CURRENT_TIMESTAMP), (38, 22, 2, NULL);
-- The command works as an actual SELECT-only role, not just a table owner.
CREATE ROLE maa_fixture_reader LOGIN;
GRANT USAGE ON SCHEMA public TO maa_fixture_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO maa_fixture_reader;
ALTER ROLE maa_fixture_reader SET default_transaction_read_only = on;
SQL

docker exec "$fixture" sh -ec 'umask 077; sed s/maa_fixture$/maa_fixture_reader/ /tmp/fixture.yaml > /tmp/reader.yaml'
schedule_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule)
printf '%s\n' "$schedule_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)["schedule"]
assert report == {
    "schema": "available", "tenantSchema": "unprepared",
    "schedules": {"total": 13, "softDeleted": 1, "verified": 2, "ownerIssues": {
        "invalid_user_id": 3, "missing_user": 1, "deleted_user": 1, "inactive_user": 1,
        "unassigned_organization": 1, "missing_primary_membership": 1,
        "conflicting_organization": 1, "inactive_organization": 1}},
    "notifications": {"total": 10, "softDeleted": 1, "verified": 2,
        "ownerIssues": {"inactive_user": 1, "missing_user": 1},
        "parentIssues": {"owner_mismatch": 2, "missing_schedule": 1, "deleted_schedule": 1, "invalid_schedule_id": 2}}
}, report
print("Built CLI schedule plan: aggregate anomalies and same-tenant owner mismatch verified")'

docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE work_schedules DROP CONSTRAINT work_schedules_pkey'
missing_key=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule)
printf '%s\n' "$missing_key" | python3 -c 'import json,sys; r=json.load(sys.stdin)["schedule"]; assert r == {"schema": "partial"}, r; print("Built CLI schedule plan: missing parent key cannot inflate counts")'
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE work_schedules ADD PRIMARY KEY (id); ALTER TABLE sys_user_departments RENAME COLUMN is_primary TO fixture_primary'
partial_org=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule)
printf '%s\n' "$partial_org" | python3 -c '
import json, sys
report = json.load(sys.stdin)
assert report["schema"] == "partial" and not report["canBootstrap"], report
schedule = report["schedule"]
assert schedule["schema"] == "available", schedule
assert schedule["schedules"]["verified"] == schedule["notifications"]["verified"] == 0, schedule
assert schedule["schedules"]["ownerIssues"]["organization_unverified"] == 6, schedule
assert schedule["notifications"]["ownerIssues"]["organization_unverified"] == 7, schedule
print("Built CLI schedule plan: structurally partial organizations remain unverified")'
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE sys_user_departments RENAME COLUMN fixture_primary TO is_primary'

docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE work_schedules ENABLE ROW LEVEL SECURITY'
if filtered=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule 2>"$scratch/rls.err"); then
  printf 'A policy-filtered report must not appear complete\n' >&2
  exit 1
fi
test -z "$filtered"
python3 - "$scratch/rls.err" <<'PY'
from pathlib import Path
import sys
assert 'SQLSTATE 42501' in Path(sys.argv[1]).read_text(), 'expected sanitized RLS denial'
print('Built CLI schedule plan: RLS-filtered counts fail closed')
PY

docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE work_schedules RENAME COLUMN user_id TO fixture_owner'
partial=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule)
printf '%s\n' "$partial" | python3 -c 'import json,sys; assert json.load(sys.stdin)["schedule"] == {"schema": "partial"}; print("Built CLI schedule plan: missing columns are not empty data")'
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE work_schedules RENAME TO fixture_schedules; ALTER TABLE work_schedule_notifications RENAME TO fixture_reminders'
absent=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule)
printf '%s\n' "$absent" | python3 -c 'import json,sys; assert json.load(sys.stdin)["schedule"] == {"schema": "absent"}; print("Built CLI schedule plan: absent module is not empty data")'

docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
CREATE SCHEMA schedule_expand_cli;
SET search_path = schedule_expand_cli;
CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL DEFAULT 1);
CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
CREATE TABLE work_schedules (id bigint PRIMARY KEY, user_id bigint NOT NULL, deleted_at timestamptz);
CREATE TABLE work_schedule_notifications (id bigint PRIMARY KEY, schedule_id bigint NOT NULL, user_id bigint NOT NULL, deleted_at timestamptz);
INSERT INTO sys_users (id) VALUES (1);
INSERT INTO sys_authorities VALUES (888, NULL);
INSERT INTO work_schedules VALUES (10, 1, NULL);
INSERT INTO work_schedule_notifications VALUES (20, 10, 1, NULL);
SQL
docker exec "$fixture" sh -ec 'umask 077; sed "s/sslmode=disable/sslmode=disable search_path=schedule_expand_cli/" /tmp/fixture.yaml > /tmp/expand.yaml'
expand_schedule() {
  docker exec "$fixture" /maa-verify/maa-server data-scope expand-schedule --config /tmp/expand.yaml --expect-db "$1" --confirm-schedule-expand
}
expect_expand_error() {
  local report
  if report=$(expand_schedule "$1" 2>"$scratch/expand.err"); then
    printf 'An unsafe schedule expansion was accepted\n' >&2
    exit 1
  fi
  test -z "$report"
  python3 -c 'from pathlib import Path; import sys; assert sys.argv[2] in Path(sys.argv[1]).read_text()' "$scratch/expand.err" "$2"
}
expect_expand_error incorrect_fixture_db '连接的数据库与 --expect-db 不一致'
expect_expand_error maa_datascope_test organization_structure_required
docker exec "$fixture" /maa-verify/maa-server data-scope bootstrap --config /tmp/expand.yaml --expect-db maa_datascope_test --confirm-bootstrap >/dev/null
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications ALTER COLUMN schedule_id DROP NOT NULL'
expect_expand_error maa_datascope_test nullable_legacy_keys
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications ALTER COLUMN schedule_id SET NOT NULL'
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'CREATE TABLE schedule_expand_cli.fixture_inherited_reminders () INHERITS (schedule_expand_cli.work_schedule_notifications)'
expect_expand_error maa_datascope_test incomplete_schedule_schema
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE schedule_expand_cli.fixture_inherited_reminders NO INHERIT schedule_expand_cli.work_schedule_notifications'
printf 'Built CLI expand-schedule: wrong database, unprepared org and unsafe legacy join shapes rejected\n'
expanded=$(expand_schedule maa_datascope_test)
printf '%s\n' "$expanded" | python3 -c 'import json,sys; assert json.load(sys.stdin)=={"schemaName":"schedule_expand_cli","tenantSchema":"expanded","applied":True}; print("Built CLI expand-schedule: structure applied on explicit target")'
repeated=$(expand_schedule maa_datascope_test)
printf '%s\n' "$repeated" | python3 -c 'import json,sys; assert json.load(sys.stdin)=={"schemaName":"schedule_expand_cli","tenantSchema":"expanded","applied":False}; print("Built CLI expand-schedule: intact expansion is a no-op")'
expanded_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/expand.yaml --module schedule)
printf '%s\n' "$expanded_plan" | python3 -c 'import json,sys; r=json.load(sys.stdin)["schedule"]; assert r["tenantSchema"]=="expanded" and r["schedules"]["total"]==r["notifications"]["total"]==1; print("Built CLI schedule plan: expanded structure without backfill")'
expect_partial_expansion() {
  docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/expand.yaml --module schedule \
    | python3 -c 'import json,sys; assert json.load(sys.stdin)["schedule"]["tenantSchema"]=="partial"'
  expect_expand_error maa_datascope_test partial_schedule_expansion
}
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications DISABLE TRIGGER ALL'
expect_partial_expansion
printf 'Built CLI expand-schedule: disabled referential integrity triggers are not accepted\n'
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications ENABLE TRIGGER ALL' \
  -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications ADD CONSTRAINT fixture_requires_tenant CHECK (tenant_id IS NOT NULL) NOT VALID'
expect_partial_expansion
printf 'Built CLI expand-schedule: a CHECK breaking legacy NULL writes is not accepted\n'
docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
SET search_path = schedule_expand_cli;
ALTER TABLE work_schedule_notifications DROP CONSTRAINT fixture_requires_tenant;
ALTER TABLE work_schedule_notifications DROP CONSTRAINT fk_work_schedule_notifications_tenant_parent,
    ADD CONSTRAINT fk_work_schedule_notifications_tenant_parent
      FOREIGN KEY (schedule_id) REFERENCES work_schedules (id) ON DELETE RESTRICT;
SQL
expect_partial_expansion
printf 'Built CLI expand-schedule: a same-name but wrong foreign key is not accepted\n'
