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
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$scratch/schedule.test" ./plugin/schedule/service
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$scratch/smart.test" ./plugin/smart/service
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$scratch/announcement.test" ./plugin/announcement/service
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
for executable in datascope.test schedule.test smart.test announcement.test maa-server; do
  docker exec -u 0 -i "$fixture" sh -ec 'dd status=none of="/maa-verify/$1"; chmod 755 "/maa-verify/$1"' sh "$executable" < "$scratch/$executable"
done
test_dsn='postgresql://maa_fixture@127.0.0.1/maa_datascope_test?sslmode=disable'
docker exec -e MAA_DATASCOPE_TEST_DSN="$test_dsn" "$fixture" /maa-verify/datascope.test -test.v
docker exec -e MAA_DATASCOPE_TEST_DSN="$test_dsn" "$fixture" /maa-verify/schedule.test -test.run '^TestSchedule(Tenant(DualWrite|CalendarRead|Inbox|CalendarEdit|Schema)|LegacySchema)Postgres$' -test.v
docker exec -e MAA_DATASCOPE_TEST_DSN="$test_dsn" "$fixture" /maa-verify/smart.test -test.run '^TestSmartDraft(Tenant(Expansion|Read|Write)|AnnouncementLifecycle)Postgres$' -test.v
docker exec -e MAA_DATASCOPE_TEST_DSN="$test_dsn" "$fixture" /maa-verify/announcement.test -test.run '^TestAnnouncementModelExpansionPostgres$' -test.v

docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL DEFAULT 1);
CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
CREATE TABLE work_schedules (id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz, title text);
CREATE TABLE work_schedule_notifications (id bigint PRIMARY KEY, schedule_id bigint, user_id bigint, deleted_at timestamptz, content text);
CREATE TABLE smart_drafts (id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz, payload text DEFAULT 'synthetic private draft payload', source_id bigint DEFAULT 7654321);
CREATE TABLE gva_announcements_info (id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz, title text DEFAULT 'synthetic private announcement title', content text DEFAULT 'synthetic private announcement content', attachments text DEFAULT 'synthetic private attachment');
CREATE TABLE gva_announcement_reads (id bigint PRIMARY KEY, user_id bigint, announcement_id bigint, deleted_at timestamptz);
INSERT INTO gva_announcements_info (id,user_id,deleted_at) VALUES (30,999,NULL),(31,1,CURRENT_TIMESTAMP),(32,1,NULL),(33,0,NULL);
INSERT INTO gva_announcement_reads VALUES (40,1,30,NULL),(41,1,31,NULL),(42,1,999,NULL),(43,1,NULL,NULL),(44,1,32,NULL),(45,999,32,NULL),(46,0,32,CURRENT_TIMESTAMP);
INSERT INTO smart_drafts (id,user_id,deleted_at) VALUES (10,1,NULL),(11,404,NULL),(12,0,CURRENT_TIMESTAMP);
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
printf '%s\n' "$plan" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["schema"]=="unprepared" and r["users"]["unassigned"]==1 and "schedule" not in r and "announcement" not in r; print("Built CLI plan: verified")'
announcement_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/fixture.yaml --module announcement)
printf '%s\n' "$announcement_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)
assert report["schema"] == "unprepared" and "schedule" not in report and "smartDraft" not in report
assert report["announcement"] == {
    "schema": "available",
    "announcements": {"total": 4, "softDeleted": 1, "currentPublisherValid": 0, "publisherIssues": {"invalid_user_id": 1, "missing_user": 1, "organization_unverified": 1}},
    "reads": {"total": 7, "softDeleted": 1, "currentReaderValid": 0, "readerIssues": {"missing_user": 1, "organization_unverified": 5}, "parentValid": 3, "parentIssues": {"invalid_announcement_id": 1, "missing_announcement": 1, "deleted_announcement": 1}}
}, report
print("Built CLI announcement plan: independent current account and parent relationships, no historical assignment inferred")'
schedule_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/fixture.yaml --module schedule)
printf '%s\n' "$schedule_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)
counts = {"total": 1, "softDeleted": 0, "verified": 0, "ownerIssues": {"organization_unverified": 1}}
assert report["schema"] == "unprepared"
assert report["schedule"] == {
    "schema": "available", "tenantSchema": "unprepared",
    "backfill": {"state": "blocked", "blockers": ["organization_not_ready", "schedule_tenant_schema_not_expanded"]},
    "schedules": counts, "notifications": dict(counts, parentIssues={}),
}, report
print("Built CLI schedule plan: legacy owners stay unverified, backfill counts withheld")'
docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/fixture.yaml --module schedule --observe-schedule-scope | python3 -c '
import json, sys
observation = json.load(sys.stdin)["schedule"]["scopeObservation"]
assert observation == {"state":"blocked", "blockers":["organization_not_ready", "schedule_tenant_schema_not_expanded"]}, observation
print("Built CLI scope observation: unprepared schema withholds both sides of the comparison")'
result=$(docker exec "$fixture" /maa-verify/maa-server data-scope bootstrap --config /tmp/fixture.yaml --expect-db maa_datascope_test --confirm-bootstrap)
printf '%s\n' "$result" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["usersAssigned"]==1 and r["report"]["schema"]=="ready"; print("Built CLI bootstrap: verified in disposable fixture")'
ready_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/fixture.yaml --module schedule)
printf '%s\n' "$ready_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)
counts = {"total": 1, "softDeleted": 0, "verified": 1, "ownerIssues": {}}
assert report["schema"] == "ready"
assert report["schedule"] == {
    "schema": "available", "tenantSchema": "unprepared",
    "backfill": {"state": "blocked", "blockers": ["schedule_tenant_schema_not_expanded"]},
    "schedules": counts, "notifications": dict(counts, parentIssues={}),
}, report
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
REVOKE SELECT ON smart_drafts FROM maa_fixture_reader;
GRANT SELECT (id,user_id,deleted_at) ON smart_drafts TO maa_fixture_reader;
REVOKE SELECT ON gva_announcements_info, gva_announcement_reads FROM maa_fixture_reader;
GRANT SELECT (id,user_id,deleted_at) ON gva_announcements_info TO maa_fixture_reader;
GRANT SELECT (id,user_id,announcement_id,deleted_at) ON gva_announcement_reads TO maa_fixture_reader;
ALTER ROLE maa_fixture_reader SET default_transaction_read_only = on;
SQL

docker exec "$fixture" sh -ec 'umask 077; sed s/maa_fixture$/maa_fixture_reader/ /tmp/fixture.yaml > /tmp/reader.yaml'
schedule_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule)
printf '%s\n' "$schedule_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)["schedule"]
assert report == {
    "schema": "available", "tenantSchema": "unprepared",
    "backfill": {"state": "blocked", "blockers": ["schedule_tenant_schema_not_expanded"]},
    "schedules": {"total": 13, "softDeleted": 1, "verified": 2, "ownerIssues": {
        "invalid_user_id": 3, "missing_user": 1, "deleted_user": 1, "inactive_user": 1,
        "unassigned_organization": 1, "missing_primary_membership": 1,
        "conflicting_organization": 1, "inactive_organization": 1}},
    "notifications": {"total": 10, "softDeleted": 1, "verified": 2,
        "ownerIssues": {"inactive_user": 1, "missing_user": 1},
        "parentIssues": {"owner_mismatch": 2, "missing_schedule": 1, "deleted_schedule": 1, "invalid_schedule_id": 2}}
}, report
print("Built CLI schedule plan: aggregate anomalies and same-tenant owner mismatch verified")'

draft_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module smart-draft)
printf '%s\n' "$draft_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)
assert "schedule" not in report, report
assert report["smartDraft"] == {"schema":"available", "tenantSchema":"unprepared", "drafts":{"total":3,"softDeleted":1,"verified":1,"ownerIssues":{"missing_user":1}},"backfill":{"state":"blocked","blockers":["smart_draft_tenant_schema_not_expanded"]}}, report
print("Built CLI smart draft plan: SELECT-only role, private columns excluded and current owner counts verified")'
announcement_plan=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module announcement)
printf '%s\n' "$announcement_plan" | python3 -c '
import json, sys
report = json.load(sys.stdin)
assert report["schema"] == "ready" and "schedule" not in report and "smartDraft" not in report
assert report["announcement"] == {
    "schema": "available",
    "announcements": {"total": 4, "softDeleted": 1, "currentPublisherValid": 1, "publisherIssues": {"invalid_user_id": 1, "missing_user": 1}},
    "reads": {"total": 7, "softDeleted": 1, "currentReaderValid": 5, "readerIssues": {"missing_user": 1}, "parentValid": 3, "parentIssues": {"invalid_announcement_id": 1, "missing_announcement": 1, "deleted_announcement": 1}}
}, report
print("Built CLI announcement plan: least-column SELECT role excludes title, content and attachments")'
for relation in gva_announcements_info gva_announcement_reads; do
  docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
    -c "ALTER TABLE $relation ENABLE ROW LEVEL SECURITY"
  if announcement_filtered=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module announcement 2>"$scratch/announcement-rls.err"); then
    printf 'A policy-filtered announcement report must fail\n' >&2
    exit 1
  fi
  test -z "$announcement_filtered"
  python3 - "$scratch/announcement-rls.err" <<'PY'
from pathlib import Path
import sys
error = Path(sys.argv[1]).read_text()
assert 'SQLSTATE 42501' in error and 'gva_announcement' not in error and 'synthetic private' not in error, error
print('Built CLI announcement plan: RLS denial is sanitized and no partial JSON escapes')
PY
  docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
    -c "ALTER TABLE $relation DISABLE ROW LEVEL SECURITY"
done
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE smart_drafts ENABLE ROW LEVEL SECURITY'
if draft_filtered=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module smart-draft 2>"$scratch/draft-rls.err"); then
  printf 'A policy-filtered smart draft report must fail\n' >&2
  exit 1
fi
test -z "$draft_filtered"
python3 - "$scratch/draft-rls.err" <<'PY'
from pathlib import Path
import sys
error = Path(sys.argv[1]).read_text()
assert 'SQLSTATE 42501' in error and 'smart_drafts' not in error and 'synthetic private draft payload' not in error, error
print('Built CLI smart draft plan: RLS denial is sanitized and no partial JSON escapes')
PY
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE smart_drafts DISABLE ROW LEVEL SECURITY'

docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
CREATE SCHEMA smart_draft_expand_cli;
SET search_path = smart_draft_expand_cli;
CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
CREATE TABLE smart_drafts (id bigint PRIMARY KEY, user_id bigint NOT NULL, deleted_at timestamptz, dedup_key text UNIQUE, payload text);
INSERT INTO sys_users VALUES (1,NULL,1);
INSERT INTO sys_authorities VALUES (888,NULL);
INSERT INTO smart_drafts VALUES (10,1,NULL,'legacy','synthetic draft'),(11,1,CURRENT_TIMESTAMP,'deleted','synthetic deleted draft');
SQL
docker exec "$fixture" sh -ec 'umask 077; sed "s/sslmode=disable/sslmode=disable search_path=smart_draft_expand_cli/" /tmp/fixture.yaml > /tmp/draft-expand.yaml'
expand_draft() {
  docker exec "$fixture" /maa-verify/maa-server data-scope expand-smart-draft --config /tmp/draft-expand.yaml --expect-db maa_datascope_test --expect-schema smart_draft_expand_cli --confirm-smart-draft-expand
}
if draft_unprepared=$(expand_draft 2>"$scratch/draft-expand.err"); then
  printf 'Smart draft expansion accepted an unprepared organization\n' >&2
  exit 1
fi
test -z "$draft_unprepared"
python3 - "$scratch/draft-expand.err" <<'PY'
from pathlib import Path
import sys
assert 'organization_structure_required' in Path(sys.argv[1]).read_text()
PY
docker exec "$fixture" /maa-verify/maa-server data-scope bootstrap --config /tmp/draft-expand.yaml --expect-db maa_datascope_test --confirm-bootstrap > /dev/null
draft_expanded=$(expand_draft)
printf '%s\n' "$draft_expanded" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r=={"schemaName":"smart_draft_expand_cli","tenantSchema":"expanded","applied":True},r'
draft_repeated=$(expand_draft)
printf '%s\n' "$draft_repeated" | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r=={"schemaName":"smart_draft_expand_cli","tenantSchema":"expanded","applied":False},r'
docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/draft-expand.yaml --module smart-draft | python3 -c '
import json,sys
r=json.load(sys.stdin)["smartDraft"]
assert r=={"schema":"available","tenantSchema":"expanded","drafts":{"total":2,"softDeleted":1,"verified":1,"ownerIssues":{}},"backfill":{"state":"available","blockers":[],"drafts":{"candidates":0,"alreadyAssigned":0,"blocked":{"historical_evidence_missing":1}}}},r
print("Built CLI expand-smart-draft: explicit target, organization gate, atomic expansion and repeat no-op verified")'
draft_nulls=$(docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -Atqc 'SELECT count(*)::text || chr(58) || count(tenant_id)::text FROM smart_draft_expand_cli.smart_drafts')
test "$draft_nulls" = '2:0'
printf 'Built CLI expand-smart-draft: all historical tenants remain NULL\n'
docker exec -i "$fixture" sh -ec 'umask 077; dd status=none of=/tmp/draft-evidence.csv' <<'CSV'
database,schema,draft_id,user_id,tenant_id
maa_datascope_test,smart_draft_expand_cli,10,1,1
CSV
docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/draft-expand.yaml --module smart-draft --smart-draft-evidence /tmp/draft-evidence.csv | python3 -c '
import json,sys
r=json.load(sys.stdin)["smartDraft"]
assert r["backfill"]=={"state":"available","blockers":[],"drafts":{"candidates":1,"alreadyAssigned":0,"blocked":{}}},r
assert r["drafts"]=={"total":2,"softDeleted":1,"verified":1,"ownerIssues":{}},r
print("Built CLI smart draft rehearsal: only matching independent history qualifies; soft-deleted draft excluded")'
draft_nulls=$(docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -Atqc 'SELECT count(*)::text || chr(58) || count(tenant_id)::text FROM smart_draft_expand_cli.smart_drafts')
test "$draft_nulls" = '2:0'
printf 'Built CLI smart draft rehearsal: all historical tenants remain NULL\n'

# Exercise the built entry point after the read-only rehearsal. Only this
# disposable schema is writable; payload/dedup fingerprints are independent of
# the command result so a count-only implementation cannot satisfy this gate.
docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
INSERT INTO smart_draft_expand_cli.smart_drafts (id,user_id,dedup_key,payload) VALUES
  (12,1,'second-batch','synthetic second draft'),
  (13,1,'no-history','synthetic missing history'),
  (14,1,'wrong-history','synthetic mismatched history');
SQL
docker exec -i "$fixture" sh -ec 'umask 077; dd status=none of=/tmp/draft-evidence.csv' <<'CSV'
database,schema,draft_id,user_id,tenant_id
maa_datascope_test,smart_draft_expand_cli,10,1,1
maa_datascope_test,smart_draft_expand_cli,11,1,1
maa_datascope_test,smart_draft_expand_cli,12,1,1
maa_datascope_test,smart_draft_expand_cli,14,999,1
CSV
draft_fixture_sql() {
  docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 "$@"
}
backfill_draft() {
  local size=$1
  shift
  docker exec "$fixture" /maa-verify/maa-server data-scope backfill-smart-draft --config /tmp/draft-expand.yaml \
    --expect-db maa_datascope_test --expect-schema smart_draft_expand_cli --batch-size "$size" \
    --smart-draft-evidence /tmp/draft-evidence.csv --confirm-smart-draft-backfill "$@"
}
assert_draft_batch() {
  python3 -c 'import json,sys; size,updated=map(int,sys.argv[1:]); r=json.load(sys.stdin); assert r=={"schemaName":"smart_draft_expand_cli","batchSize":size,"draftsUpdated":updated},r' "$@"
}
expect_draft_error() {
  local reason=$1 report
  shift
  if report=$(backfill_draft "$@" 2>"$scratch/draft-backfill.err"); then
    printf 'An unsafe smart draft backfill was accepted\n' >&2
    exit 1
  fi
  test -z "$report"
  python3 -c 'from pathlib import Path; import sys; error=Path(sys.argv[1]).read_text(); assert sys.argv[2] in error,error; assert "synthetic" not in error and "smart_drafts" not in error,error' "$scratch/draft-backfill.err" "$reason"
}
draft_fingerprint=$(draft_fixture_sql -Atqc "SELECT jsonb_agg(to_jsonb(d)-'tenant_id' ORDER BY id)::text FROM smart_draft_expand_cli.smart_drafts d")
expect_draft_error '连接的数据库与 --expect-db 不一致' 1 --expect-db wrong_fixture
expect_draft_error '连接的 schema 与 --expect-schema 不一致' 1 --expect-schema wrong_fixture
expect_draft_error '--smart-draft-evidence' 1 --smart-draft-evidence=
# A non-tenant CHECK left unvalidated accepts the legacy fixture, then fails
# during UPDATE. The command must roll back every row in the selected batch.
draft_fixture_sql -c 'ALTER TABLE smart_draft_expand_cli.smart_drafts ADD CONSTRAINT fixture_reject_draft_update CHECK (id <> 12) NOT VALID'
expect_draft_error 'SQLSTATE 23514' 500
test "$(draft_fixture_sql -Atqc 'SELECT count(tenant_id) FROM smart_draft_expand_cli.smart_drafts')" = 0
draft_fixture_sql -c 'ALTER TABLE smart_draft_expand_cli.smart_drafts DROP CONSTRAINT fixture_reject_draft_update'
backfill_draft 1 | assert_draft_batch 1 1
draft_tenants=$(draft_fixture_sql -Atqc "SELECT string_agg(id::text||'='||COALESCE(tenant_id::text,'NULL'),',' ORDER BY id) FROM smart_draft_expand_cli.smart_drafts")
test "$draft_tenants" = '10=1,11=NULL,12=NULL,13=NULL,14=NULL'
backfill_draft 500 | assert_draft_batch 500 1
backfill_draft 500 | assert_draft_batch 500 0
draft_after_fingerprint=$(draft_fixture_sql -Atqc "SELECT jsonb_agg(to_jsonb(d)-'tenant_id' ORDER BY id)::text FROM smart_draft_expand_cli.smart_drafts d")
test "$draft_after_fingerprint" = "$draft_fingerprint"
docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/draft-expand.yaml --module smart-draft --smart-draft-evidence /tmp/draft-evidence.csv | python3 -c '
import json,sys
r=json.load(sys.stdin)["smartDraft"]
assert r["backfill"]=={"state":"available","blockers":[],"drafts":{"candidates":0,"alreadyAssigned":2,"blocked":{"historical_evidence_missing":1,"historical_evidence_mismatch":1}}},r
assert r["drafts"]=={"total":5,"softDeleted":1,"verified":4,"ownerIssues":{}},r
print("Built CLI backfill-smart-draft: exact target, atomic constraint rollback, single batch cap, evidence isolation, unchanged private columns and repeat no-op verified")'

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
if filtered=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/reader.yaml --module schedule --observe-schedule-scope 2>"$scratch/rls.err"); then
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
printf '%s\n' "$expanded_plan" | python3 -c '
import json, sys
r = json.load(sys.stdin)["schedule"]
assert r["tenantSchema"] == "expanded" and r["schedules"]["total"] == r["notifications"]["total"] == 1
assert r["backfill"] == {
    "state": "available", "blockers": [],
    "schedules": {"candidates": 0, "alreadyAssigned": 0, "blocked": {"historical_evidence_missing": 1}},
    "notifications": {"candidates": 0, "alreadyAssigned": 0, "blocked": {"historical_evidence_missing": 1}},
}, r
print("Built CLI schedule backfill plan: current membership does not prove historical ownership")'

write_schedule_evidence() {
  local path=$1
  shift
  printf '%s\n' 'database,schema,schedule_id,user_id,tenant_id' "$@" | \
    docker exec -i "$fixture" sh -ec 'umask 077; dd status=none of="$1"' sh "$path"
}
schedule_evidence=/tmp/schedule-evidence.csv
write_schedule_evidence "$schedule_evidence" 'maa_datascope_test,schedule_expand_cli,10,1,1'
plan_schedule_fixture() {
  docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/expand.yaml --module schedule "$@"
}
plan_schedule_fixture --observe-schedule-scope | python3 -c '
import json, sys
schedule = json.load(sys.stdin)["schedule"]
assert schedule["tenantSchema"] == "expanded", schedule
assert schedule["scopeObservation"] == {"state":"blocked", "blockers":["schedule_notification_read_state_unavailable"]}, schedule
print("Built CLI scope observation: missing read_at is not an empty comparison")'
expanded_plan=$(plan_schedule_fixture --schedule-evidence "$schedule_evidence")
printf '%s\n' "$expanded_plan" | python3 -c '
import json, sys
b = json.load(sys.stdin)["schedule"]["backfill"]
assert b == {
    "state": "available", "blockers": [],
    "schedules": {"candidates": 1, "alreadyAssigned": 0, "blocked": {}},
    "notifications": {"candidates": 0, "alreadyAssigned": 0, "waitingForParent": 1, "blocked": {}},
}, b
print("Built CLI schedule backfill plan: matching evidence enables the exact parent and its reminders")'

backfill_schedule() {
  local size=$1
  shift
  docker exec "$fixture" /maa-verify/maa-server data-scope backfill-schedule --config /tmp/expand.yaml \
    --expect-db maa_datascope_test --expect-schema schedule_expand_cli --batch-size "$size" \
    --schedule-evidence "$schedule_evidence" --confirm-schedule-backfill "$@"
}
expect_backfill_error() {
  local reason=$1 report
  shift
  if report=$(backfill_schedule "$@" 2>"$scratch/backfill.err"); then
    printf 'An unsafe schedule backfill was accepted\n' >&2
    exit 1
  fi
  test -z "$report"
  python3 -c 'from pathlib import Path; import sys; assert sys.argv[2] in Path(sys.argv[1]).read_text()' "$scratch/backfill.err" "$reason"
}
schedule_fixture_sql() {
  docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 "$@"
}
assert_backfill_batch() {
  python3 -c '
import json, sys
size, schedules, notifications = map(int, sys.argv[1:])
r = json.load(sys.stdin)
assert r == {"schemaName": "schedule_expand_cli", "batchSize": size, "schedulesUpdated": schedules, "notificationsUpdated": notifications}, r' "$@"
}
expect_backfill_error '连接的数据库与 --expect-db 不一致' 1 --expect-db wrong_fixture
expect_backfill_error '连接的 schema 与 --expect-schema 不一致' 1 --expect-schema wrong_fixture
expect_backfill_error '必须提供 --schedule-evidence' 2 --schedule-evidence=
wrong_evidence=/tmp/wrong-evidence.csv
for triple in '10,2,1' '10,1,2'; do
  write_schedule_evidence "$wrong_evidence" "maa_datascope_test,schedule_expand_cli,$triple"
  plan_schedule_fixture --schedule-evidence "$wrong_evidence" | python3 -c '
import json, sys
b = json.load(sys.stdin)["schedule"]["backfill"]
for table in ("schedules", "notifications"):
    assert b[table] == {"candidates":0,"alreadyAssigned":0,"blocked":{"historical_evidence_mismatch":1}}, b'
  backfill_schedule 2 --schedule-evidence "$wrong_evidence" | assert_backfill_batch 2 0 0
done
for target in 'wrong_database,schedule_expand_cli' 'maa_datascope_test,wrong_schema'; do
  write_schedule_evidence "$wrong_evidence" "$target,10,1,1"
  expect_backfill_error '日程证据与目标数据库或 schema 不一致' 2 --schedule-evidence "$wrong_evidence"
  if wrong_plan=$(plan_schedule_fixture --schedule-evidence "$wrong_evidence" 2>"$scratch/evidence.err"); then
    printf 'Historical evidence for another target was accepted\n' >&2
    exit 1
  fi
  test -z "$wrong_plan"
  python3 -c 'from pathlib import Path; import sys; assert "日程证据与目标数据库或 schema 不一致" in Path(sys.argv[1]).read_text()' "$scratch/evidence.err"
done
printf 'Built CLI schedule backfill: absent, mismatched and wrong-target evidence never writes\n'
# Hold an ordinary writer's table lock on a second connection until the
# command's bounded lock wait has failed. No timing delay is needed.
coproc fixture_lock { schedule_fixture_sql -XqAt; }
fixture_lock_pid=$fixture_lock_PID
printf "BEGIN;\nLOCK TABLE schedule_expand_cli.sys_user_departments IN ROW EXCLUSIVE MODE;\nSELECT 'locked';\n" >&"${fixture_lock[1]}"
IFS= read -r -t 5 lock_status <&"${fixture_lock[0]}"
[[ "$lock_status" == locked ]]
expect_backfill_error 'SQLSTATE 55P03' 2
printf 'ROLLBACK;\n\\q\n' >&"${fixture_lock[1]}"
wait "$fixture_lock_pid"
unchanged_plan=$(plan_schedule_fixture --schedule-evidence "$schedule_evidence")
[[ "$unchanged_plan" == "$expanded_plan" ]]
printf 'Built CLI backfill-schedule: competing writer times out without changes\n'
schedule_fixture_sql -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications DROP CONSTRAINT work_schedule_notifications_pkey; ALTER TABLE schedule_expand_cli.work_schedule_notifications RENAME COLUMN id TO fixture_id'
[[ $(plan_schedule_fixture --schedule-evidence "$schedule_evidence") == "$expanded_plan" ]]
expect_backfill_error stable_schedule_keys_required 1
schedule_fixture_sql -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications RENAME COLUMN fixture_id TO id; ALTER TABLE schedule_expand_cli.work_schedule_notifications ADD PRIMARY KEY (id)'
schedule_fixture_sql <<'SQL'
SET search_path = schedule_expand_cli;
CREATE FUNCTION fixture_update_hook() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END; $$;
CREATE TRIGGER fixture_update_hook BEFORE UPDATE ON work_schedules FOR EACH ROW EXECUTE FUNCTION fixture_update_hook();
SQL
expect_backfill_error unsafe_schedule_write_hooks 1
schedule_fixture_sql <<'SQL'
SET search_path = schedule_expand_cli;
DROP TRIGGER fixture_update_hook ON work_schedules;
DROP FUNCTION fixture_update_hook();
CREATE RULE fixture_update_rule AS ON UPDATE TO work_schedules DO INSTEAD NOTHING;
SQL
expect_backfill_error unsafe_schedule_write_hooks 1
schedule_fixture_sql <<'SQL'
SET search_path = schedule_expand_cli;
DROP RULE fixture_update_rule ON work_schedules;
-- The check passes before the batch but fails during its reminder update.
CREATE FUNCTION fixture_parent_empty() RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT tenant_id IS NULL FROM schedule_expand_cli.work_schedules WHERE id = 10
$$;
ALTER TABLE work_schedule_notifications ADD CONSTRAINT fixture_parent_empty CHECK (fixture_parent_empty());
SQL
expect_backfill_error 'SQLSTATE 23514' 2
rollback_plan=$(plan_schedule_fixture --schedule-evidence "$schedule_evidence")
[[ "$rollback_plan" == "$expanded_plan" ]]
schedule_fixture_sql <<'SQL'
SET search_path = schedule_expand_cli;
ALTER TABLE work_schedule_notifications DROP CONSTRAINT fixture_parent_empty;
DROP FUNCTION fixture_parent_empty();
UPDATE sys_users SET enable = 2 WHERE id = 1;
SQL
backfill_schedule 2 | assert_backfill_batch 2 0 0
schedule_fixture_sql -c 'UPDATE schedule_expand_cli.sys_users SET enable = 1 WHERE id = 1'
backfill_schedule 2 | assert_backfill_batch 2 1 1
printf 'Built CLI backfill-schedule: target/key/hook gates, revalidation and atomic parent/reminder batch\n'
schedule_fixture_sql -c 'UPDATE schedule_expand_cli.work_schedule_notifications SET tenant_id = NULL; UPDATE schedule_expand_cli.work_schedules SET tenant_id = NULL'
backfill_schedule 1 | assert_backfill_batch 1 1 0
plan_schedule_fixture | python3 -c '
import json, sys
b = json.load(sys.stdin)["schedule"]["backfill"]
assert b["schedules"] == {"candidates":0,"alreadyAssigned":1,"blocked":{}}, b
assert b["notifications"] == {"candidates":0,"alreadyAssigned":0,"blocked":{"historical_evidence_missing":1}}, b
print("Built CLI schedule backfill plan: a stored parent tenant does not substitute for evidence")'
backfill_schedule 1 | assert_backfill_batch 1 0 1
backfill_schedule 1 | assert_backfill_batch 1 0 0
printf 'Built CLI backfill-schedule: total cap, parent before reminder, repeat no-op\n'
schedule_fixture_sql -c 'UPDATE schedule_expand_cli.work_schedule_notifications SET tenant_id = NULL; UPDATE schedule_expand_cli.work_schedules SET tenant_id = NULL'

docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
SET search_path = schedule_expand_cli;
INSERT INTO sys_tenants (code, name) VALUES ('other', 'synthetic tenant');
INSERT INTO sys_departments (tenant_id, code, name, path)
    SELECT id, 'root', 'synthetic department', '/' FROM sys_tenants WHERE code = 'other';
INSERT INTO sys_users (id, tenant_id, primary_department_id, enable)
    SELECT 2, d.tenant_id, d.id, 1 FROM sys_departments d JOIN sys_tenants t ON t.id = d.tenant_id WHERE t.code = 'other'
    UNION ALL
    SELECT fixture.id, u.tenant_id, u.primary_department_id, fixture.enable FROM sys_users u
    CROSS JOIN (VALUES (3, 1), (4, 2)) fixture(id, enable) WHERE u.id = 1;
INSERT INTO sys_users (id) VALUES (5);
INSERT INTO sys_user_departments (tenant_id, user_id, department_id, is_primary)
    SELECT tenant_id, id, primary_department_id, true FROM sys_users WHERE id IN (2, 3, 4);
UPDATE work_schedules SET tenant_id = (SELECT tenant_id FROM sys_users WHERE id = 1) WHERE id = 10;
INSERT INTO work_schedules (id, user_id, deleted_at, tenant_id) VALUES
    (11, 1, NULL, NULL), (12, 2, NULL, (SELECT tenant_id FROM sys_users WHERE id = 2)),
    (13, 4, NULL, NULL), (14, 1, CURRENT_TIMESTAMP, NULL), (16, 5, NULL, NULL), (17, 1, NULL, NULL);
INSERT INTO work_schedule_notifications (id, schedule_id, user_id, deleted_at, tenant_id) VALUES
    (21, 10, 1, NULL, (SELECT tenant_id FROM sys_users WHERE id = 1)),
    (22, 12, 2, NULL, NULL), (23, 10, 3, NULL, NULL), (24, 11, 1, NULL, NULL),
    (25, 14, 1, NULL, NULL), (26, 10, 1, CURRENT_TIMESTAMP, NULL),
    (27, 999, 1, NULL, NULL), (31, 13, 4, NULL, NULL), (32, 16, 5, NULL, NULL), (33, 17, 1, NULL, NULL),
    (34, 13, 1, NULL, NULL); -- active recipient, inactive parent's owner
-- Simulate mismatched values left by a historical import into this disposable database.
-- The resulting catalog shape is intact, so a rehearsal still has to flag row drift.
BEGIN;
ALTER TABLE work_schedules DISABLE TRIGGER ALL;
ALTER TABLE work_schedule_notifications DISABLE TRIGGER ALL;
INSERT INTO work_schedules (id, user_id, tenant_id) VALUES (15, 1, (SELECT tenant_id FROM sys_users WHERE id = 2));
INSERT INTO work_schedule_notifications (id, schedule_id, user_id, tenant_id) VALUES
    (28, 15, 1, NULL), (29, 10, 1, (SELECT tenant_id FROM sys_users WHERE id = 2)),
    (30, 11, 1, (SELECT tenant_id FROM sys_users WHERE id = 1));
ALTER TABLE work_schedule_notifications ENABLE TRIGGER ALL;
ALTER TABLE work_schedules ENABLE TRIGGER ALL;
COMMIT;
GRANT USAGE ON SCHEMA schedule_expand_cli TO maa_fixture_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA schedule_expand_cli TO maa_fixture_reader;
SQL
docker exec "$fixture" sh -ec 'umask 077; sed s/maa_fixture$/maa_fixture_reader/ /tmp/expand.yaml > /tmp/expand-reader.yaml'
other_fixture_tenant=$(schedule_fixture_sql -XqAt -c "SELECT id FROM schedule_expand_cli.sys_tenants WHERE code = 'other'")
write_schedule_evidence "$schedule_evidence" \
  'maa_datascope_test,schedule_expand_cli,10,1,1' \
  'maa_datascope_test,schedule_expand_cli,11,1,1' \
  "maa_datascope_test,schedule_expand_cli,12,2,$other_fixture_tenant" \
  'maa_datascope_test,schedule_expand_cli,14,1,1'
rehearse_schedule() {
  docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/expand-reader.yaml --module schedule \
    --schedule-evidence "$schedule_evidence" "$@"
}
# Mark one already scoped and one legacy-only reminder read so that the
# observer must distinguish unread counts from the unpaginated list totals.
schedule_fixture_sql -c 'ALTER TABLE schedule_expand_cli.work_schedule_notifications ADD COLUMN read_at timestamptz; UPDATE schedule_expand_cli.work_schedule_notifications SET read_at = CURRENT_TIMESTAMP WHERE id IN (21, 24)'
rehearsal=$(rehearse_schedule)
observed=$(rehearse_schedule --observe-schedule-scope)
observed_without_evidence=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/expand-reader.yaml --module schedule --observe-schedule-scope)
python3 - "$rehearsal" "$observed" "$observed_without_evidence" <<'PY'
import json, sys
baseline, measured, without_evidence = map(json.loads, sys.argv[1:])
observation = measured["schedule"].pop("scopeObservation")
assert baseline == measured, measured
assert observation == without_evidence["schedule"]["scopeObservation"], without_evidence
assert observation == {
    "state": "available", "blockers": [],
    "schedules": {"legacyEligible": 6, "scopedEligible": 2, "excluded": {
        "missing_tenant": 2, "tenant_mismatch": 1, "unassigned_organization": 1,
    }},
    "notifications": {"legacyEligible": 9, "scopedEligible": 1, "legacyUnread": 7, "scopedUnread": 0, "excluded": {
        "missing_tenant": 4, "parent_tenant_mismatch": 1,
        "tenant_mismatch": 1, "missing_parent_tenant": 1, "unassigned_organization": 1,
    }},
}, observation
assert baseline["schedule"]["notifications"]["parentIssues"] == {"owner_mismatch": 2, "deleted_schedule": 1, "missing_schedule": 1}, baseline
print("Built CLI scope observation: same-owner inbox baseline, independent of evidence; historical mismatch still reported")
PY
printf '%s\n' "$rehearsal" | python3 -c '
import json, sys
report = json.load(sys.stdin)
assert report["schema"] == "ready" and not report["canBootstrap"] and "multiple_tenants" in report["blockers"], report
schedule = report["schedule"]
backfill = schedule["backfill"]
assert backfill == {
    "state": "available", "blockers": [],
    "schedules": {"candidates": 1, "alreadyAssigned": 2, "blocked": {
        "inactive_user": 1, "tenant_mismatch": 1, "unassigned_organization": 1, "historical_evidence_missing": 1,
    }},
    "notifications": {"candidates": 2, "alreadyAssigned": 1, "waitingForParent": 1, "blocked": {
        "owner_mismatch": 2, "deleted_schedule": 1, "missing_schedule": 1, "inactive_user": 1,
        "tenant_mismatch": 1, "parent_tenant_mismatch": 2, "unassigned_organization": 1, "historical_evidence_missing": 1,
    }},
}, schedule
for table in ("schedules", "notifications"):
    b = backfill[table]
    assert schedule[table]["softDeleted"] == 1
    assert schedule[table]["total"] - schedule[table]["softDeleted"] == b["candidates"] + b["alreadyAssigned"] + b.get("waitingForParent", 0) + sum(b["blocked"].values())
print("Built CLI schedule backfill plan: read-only multi-tenant, exact owner, stored drift and soft-delete verified")'

backfill_schedule 2 | assert_backfill_batch 2 1 1
backfill_schedule 2 | assert_backfill_batch 2 0 2
backfill_schedule 2 | assert_backfill_batch 2 0 0
rehearse_schedule --observe-schedule-scope | python3 -c '
import json, sys
s = json.load(sys.stdin)["schedule"]
b = s["backfill"]
assert b["schedules"] == {"candidates": 0, "alreadyAssigned": 3, "blocked": {
    "inactive_user": 1, "tenant_mismatch": 1, "unassigned_organization": 1, "historical_evidence_missing": 1,
}}, b
assert b["notifications"] == {"candidates": 0, "alreadyAssigned": 5, "blocked": {
    "owner_mismatch": 2, "deleted_schedule": 1, "missing_schedule": 1, "inactive_user": 1,
    "tenant_mismatch": 1, "parent_tenant_mismatch": 1, "unassigned_organization": 1, "historical_evidence_missing": 1,
}}, b
print("Built CLI backfill-schedule: mixed candidates filled; mismatched and unverified rows untouched")
o = s["scopeObservation"]
assert o["schedules"]["legacyEligible"] == 6 and o["schedules"]["scopedEligible"] == 3, o
n = o["notifications"]
assert (n["legacyEligible"], n["scopedEligible"], n["legacyUnread"], n["scopedUnread"]) == (9, 5, 7, 3), o
print("Built CLI scope observation: stored assignments raise scoped counts, not legacy counts")'

docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE schedule_expand_cli.sys_user_departments RENAME COLUMN is_primary TO fixture_primary'
rehearse_schedule | python3 -c '
import json, sys
r = json.load(sys.stdin)
assert r["schema"] == "partial" and r["schedule"]["tenantSchema"] == "expanded", r
assert r["schedule"]["backfill"] == {"state": "blocked", "blockers": ["organization_not_ready"]}, r
print("Built CLI schedule backfill plan: expanded tables do not bypass partial organization")'
docker exec "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 \
  -c 'ALTER TABLE schedule_expand_cli.sys_user_departments RENAME COLUMN fixture_primary TO is_primary'

expect_partial_expansion() {
  rehearse_schedule | python3 -c '
import json, sys
s = json.load(sys.stdin)["schedule"]
assert s["tenantSchema"] == "partial", s
assert s["backfill"] == {"state": "blocked", "blockers": ["schedule_tenant_schema_not_expanded"]}, s'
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
-- Remove the synthetic orphan so this case isolates the wrong key definition.
DELETE FROM work_schedule_notifications WHERE id = 27;
ALTER TABLE work_schedule_notifications DROP CONSTRAINT fk_work_schedule_notifications_tenant_parent,
    ADD CONSTRAINT fk_work_schedule_notifications_tenant_parent
      FOREIGN KEY (schedule_id) REFERENCES work_schedules (id) ON DELETE RESTRICT;
SQL
expect_partial_expansion
printf 'Built CLI expand-schedule: a same-name but wrong foreign key is not accepted\n'

# R34: use a separate, ordinary legacy announcement schema. The R32 report
# above deliberately includes nullable and orphan read keys for statistics.
docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
CREATE SCHEMA announcement_expand_cli;
SET search_path = announcement_expand_cli;
CREATE TABLE sys_users(id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
CREATE TABLE sys_authorities(authority_id bigint PRIMARY KEY, deleted_at timestamptz);
CREATE TABLE gva_announcements_info(id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz, title text, content text);
CREATE TABLE gva_announcement_reads(id bigint PRIMARY KEY, user_id bigint NOT NULL, announcement_id bigint NOT NULL, deleted_at timestamptz);
CREATE UNIQUE INDEX idx_announcement_user_read ON gva_announcement_reads(user_id,announcement_id);
INSERT INTO sys_users VALUES(1,NULL,1),(2,NULL,1);
INSERT INTO sys_authorities VALUES(888,NULL);
INSERT INTO gva_announcements_info VALUES(10,1,NULL,'historical title','historical content'),(11,NULL,NULL,'unknown publisher','unknown ownership');
INSERT INTO gva_announcement_reads VALUES(20,2,10,NULL),(21,404,999,NULL);
SQL
docker exec -i "$fixture" sh -ec 'umask 077; dd status=none of=/tmp/announcement-expand.yaml' <<'YAML'
system:
  db-type: pgsql
pgsql:
  path: 127.0.0.1
  port: '5432'
  db-name: maa_datascope_test
  username: maa_fixture
  config: sslmode=disable search_path=announcement_expand_cli
YAML
docker exec "$fixture" /maa-verify/maa-server data-scope bootstrap --config /tmp/announcement-expand.yaml --expect-db maa_datascope_test --confirm-bootstrap >/dev/null
announcement_before=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/announcement-expand.yaml --module announcement)
expand_announcement() {
  docker exec "$fixture" /maa-verify/maa-server data-scope expand-announcement --config /tmp/announcement-expand.yaml \
    --expect-db maa_datascope_test --expect-schema announcement_expand_cli --confirm-announcement-expand "$@"
}
expect_announcement_error() {
  local reason=$1
  shift
  if docker exec "$fixture" /maa-verify/maa-server data-scope expand-announcement "$@" >"$scratch/announcement.stdout" 2>"$scratch/announcement.stderr"; then
    printf 'Unexpected announcement expansion success\n' >&2
    exit 1
  fi
  test ! -s "$scratch/announcement.stdout"
  python3 - "$scratch/announcement.stderr" "$reason" <<'PY'
import pathlib,sys
text=pathlib.Path(sys.argv[1]).read_text()
assert sys.argv[2] in text, text
assert 'historical content' not in text and 'fixture-private' not in text, text
PY
}
expect_announcement_error '公告扩展必须同时指定' --config /missing-fixture.yaml --expect-db maa_datascope_test --confirm-announcement-expand
expect_announcement_error '公告扩展不接受其他命令参数' --config /missing-fixture.yaml --expect-db maa_datascope_test --expect-schema announcement_expand_cli --confirm-announcement-expand --module=
expect_announcement_error '公告扩展不接受其他命令参数' --config /missing-fixture.yaml --expect-db maa_datascope_test --expect-schema announcement_expand_cli --confirm-announcement-expand --confirm-bootstrap=false
expand_announcement | python3 -c 'import json,sys; assert json.load(sys.stdin)=={"schemaName":"announcement_expand_cli","tenantSchema":"expanded","applied":True}; print("Built CLI expand-announcement: atomic nullable ownership expansion verified")'
announcement_after=$(docker exec "$fixture" /maa-verify/maa-server data-scope plan --config /tmp/announcement-expand.yaml --module announcement)
test "$announcement_before" = "$announcement_after"
expand_announcement | python3 -c 'import json,sys; assert json.load(sys.stdin)=={"schemaName":"announcement_expand_cli","tenantSchema":"expanded","applied":False}; print("Built CLI expand-announcement: locked idempotency and unchanged R32 report verified")'
docker exec -i "$fixture" psql -h 127.0.0.1 -U maa_fixture -d maa_datascope_test -v ON_ERROR_STOP=1 <<'SQL'
SET search_path=announcement_expand_cli;
DO $$ BEGIN
  IF EXISTS(SELECT 1 FROM gva_announcements_info WHERE tenant_id IS NOT NULL OR department_id IS NOT NULL OR created_by IS NOT NULL)
    OR EXISTS(SELECT 1 FROM gva_announcement_reads WHERE tenant_id IS NOT NULL)
    OR (SELECT content FROM gva_announcements_info WHERE id=10)<>'historical content'
    OR (SELECT count(*) FROM gva_announcement_reads)<>2 THEN
    RAISE EXCEPTION 'expansion changed historical data';
  END IF;
END $$;
INSERT INTO gva_announcements_info(id,user_id,title) VALUES(12,NULL,'legacy new');
INSERT INTO gva_announcement_reads(id,user_id,announcement_id) VALUES(22,2,12);
UPDATE gva_announcements_info SET user_id=404 WHERE id=12;
INSERT INTO gva_announcement_reads(id,user_id,announcement_id) VALUES(23,2,12) ON CONFLICT(user_id,announcement_id) DO NOTHING;
ALTER TABLE gva_announcements_info ALTER COLUMN created_by SET DEFAULT 1;
SQL
expect_announcement_error 'partial_announcement_expansion' --config /tmp/announcement-expand.yaml --expect-db maa_datascope_test --expect-schema announcement_expand_cli --confirm-announcement-expand
printf 'Built CLI expand-announcement: old NULL writes and read uniqueness preserved; drift fails without JSON\n'
