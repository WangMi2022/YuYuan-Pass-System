package datascope

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestAnnouncementExpansionPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run datascope/verify-postgres.sh with disposable PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	exec := func(t *testing.T, statement string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	config := func(t *testing.T, schema, user, options string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		body := fmt.Sprintf("system:\n  db-type: pgsql\npgsql:\n  path: 127.0.0.1\n  port: '5432'\n  db-name: maa_datascope_test\n  username: %s\n  config: sslmode=disable application_name=maa_announcement_expand_fixture search_path=%s %s\n", user, schema, options)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	invoke := func(callCtx context.Context, path, mode string, args ...string) ([]byte, error) {
		var out bytes.Buffer
		err := Run(callCtx, append([]string{mode, "--config", path}, args...), &out)
		return out.Bytes(), err
	}
	fixture := func(t *testing.T, schema string, organization bool) string {
		t.Helper()
		exec(t, `CREATE SCHEMA `+pgx.Identifier{schema}.Sanitize()+`; SET search_path = `+pgx.Identifier{schema}.Sanitize()+`;
CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
CREATE TABLE gva_announcements_info (id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz, title text, content text);
CREATE TABLE gva_announcement_reads (id bigint PRIMARY KEY, user_id bigint NOT NULL, announcement_id bigint NOT NULL, deleted_at timestamptz, read_at timestamptz);
CREATE UNIQUE INDEX idx_announcement_user_read ON gva_announcement_reads (user_id,announcement_id);
INSERT INTO sys_users VALUES (1,NULL,1),(2,NULL,1),(3,NULL,1);
INSERT INTO sys_authorities VALUES (888,NULL);
INSERT INTO gva_announcements_info VALUES (10,1,NULL,'original','historical body'),(11,NULL,NULL,'unknown','no publisher'),(12,404,CURRENT_TIMESTAMP,'deleted','orphan editor');
INSERT INTO gva_announcement_reads VALUES (20,2,10,NULL,'2025-01-01'),(21,404,999,NULL,'2025-01-02'),(22,3,12,CURRENT_TIMESTAMP,'2025-01-03')`)
		path := config(t, schema, "maa_fixture", "")
		if organization {
			if output, err := invoke(ctx, path, "bootstrap", "--expect-db", cfg.Database, "--confirm-bootstrap"); err != nil {
				t.Fatalf("fixture bootstrap: %q %v", output, err)
			}
		}
		return path
	}
	expand := func(callCtx context.Context, path, schema string) ([]byte, error) {
		return invoke(callCtx, path, "expand-announcement", "--expect-db", cfg.Database, "--expect-schema", schema, "--confirm-announcement-expand")
	}
	applied := func(t *testing.T, output []byte, err error, schema string, want bool) {
		t.Helper()
		var got map[string]any
		if err != nil || json.Unmarshal(output, &got) != nil || len(got) != 3 || got["schemaName"] != schema || got["tenantSchema"] != "expanded" || got["applied"] != want {
			t.Fatalf("expansion want applied=%t: %q %v", want, output, err)
		}
	}
	denied := func(t *testing.T, output []byte, err error, reason string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), reason) || len(output) != 0 {
			t.Fatalf("wanted %s without JSON: %q %v", reason, output, err)
		}
	}
	catalogFingerprint := func(t *testing.T) string {
		t.Helper()
		var result string
		if err := pool.QueryRowContext(ctx, `WITH roots AS (SELECT oid FROM pg_class WHERE relnamespace=current_schema()::regnamespace)
SELECT jsonb_build_array(
 (SELECT jsonb_agg(to_jsonb(a) ORDER BY a.attrelid,a.attnum) FROM pg_attribute a WHERE a.attrelid IN (SELECT oid FROM roots)),
 (SELECT jsonb_agg(to_jsonb(c) ORDER BY c.oid) FROM pg_constraint c WHERE c.connamespace=current_schema()::regnamespace),
 (SELECT jsonb_agg(to_jsonb(i) ORDER BY i.indexrelid) FROM pg_index i WHERE i.indrelid IN (SELECT oid FROM roots)),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY t.oid) FROM pg_trigger t WHERE t.tgrelid IN (SELECT oid FROM roots)),
 (SELECT jsonb_agg(to_jsonb(a) ORDER BY id) FROM gva_announcements_info a),
 (SELECT jsonb_agg(to_jsonb(r) ORDER BY id) FROM gva_announcement_reads r))::text`).Scan(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	t.Run("tenant integrity distinguishes department creator reader and publisher", func(t *testing.T) {
		const schema = "scope_announcement_expand_integrity"
		path := fixture(t, schema, true)
		out, err := expand(ctx, path, schema)
		applied(t, out, err, schema, true)
		exec(t, `INSERT INTO sys_tenants(code,name) VALUES ('peer','peer');
INSERT INTO sys_departments(tenant_id,code,name,path) VALUES (2,'root','peer root','/');
INSERT INTO sys_users(id,enable,tenant_id,primary_department_id) VALUES (4,1,2,2);
UPDATE gva_announcements_info SET tenant_id=1,department_id=1,created_by=3,user_id=404 WHERE id=10;
UPDATE gva_announcements_info SET tenant_id=1,department_id=1 WHERE id=11;
UPDATE gva_announcement_reads SET tenant_id=1 WHERE id=20;
INSERT INTO gva_announcement_reads(id,user_id,announcement_id,tenant_id) VALUES (23,1,11,1)`)
		for _, tc := range []struct{ sql, code, constraint string }{
			{`UPDATE gva_announcements_info SET department_id=2 WHERE id=10`, "23503", "fk_gva_announcements_tenant_department"},
			{`UPDATE gva_announcements_info SET department_id=NULL WHERE id=10`, "23503", "fk_gva_announcements_tenant_department"},
			{`UPDATE gva_announcements_info SET created_by=4 WHERE id=10`, "23503", "fk_gva_announcements_tenant_creator"},
			{`UPDATE gva_announcements_info SET created_by=1 WHERE id=12`, "23514", "ck_gva_announcements_creator_tenant"},
			{`UPDATE gva_announcement_reads SET announcement_id=12 WHERE id=20`, "23503", "fk_gva_announcement_reads_tenant_announcement"},
			{`UPDATE gva_announcement_reads SET user_id=4 WHERE id=20`, "23503", "fk_gva_announcement_reads_tenant_user"},
			{`UPDATE gva_announcement_reads SET user_id=999 WHERE id=20`, "23503", "fk_gva_announcement_reads_tenant_user"},
			{`DELETE FROM gva_announcements_info WHERE id=10`, "23001", "fk_gva_announcement_reads_tenant_announcement"},
			{`INSERT INTO gva_announcement_reads(id,user_id,announcement_id) VALUES (25,3,12)`, "23505", "idx_announcement_user_read"},
		} {
			_, err := pool.ExecContext(ctx, tc.sql)
			var pgerr *pgconn.PgError
			if !errors.As(err, &pgerr) || pgerr.Code != tc.code || pgerr.ConstraintName != tc.constraint {
				t.Fatalf("integrity %s: %v", tc.constraint, err)
			}
		}
		// This DDL stage deliberately does not promise creator immutability.
		// Later authenticated write interfaces must enforce that separate rule.
		exec(t, `UPDATE gva_announcements_info SET created_by=1,user_id=NULL WHERE id=10`)
		out, err = expand(ctx, path, schema)
		applied(t, out, err, schema, false)
	})

	t.Run("target schema configuration origin and cancellation guards", func(t *testing.T) {
		const schema = "scope_announcement_expand_target"
		path := fixture(t, schema, true)
		for _, tc := range []struct {
			db, schema string
			want       error
		}{
			{"fixture-private-database", schema, ErrDatabaseMismatch}, {cfg.Database, "fixture-private-schema", ErrSchemaMismatch},
		} {
			out, err := invoke(ctx, path, "expand-announcement", "--expect-db", tc.db, "--expect-schema", tc.schema, "--confirm-announcement-expand")
			if !errors.Is(err, tc.want) || len(out) != 0 || strings.Contains(err.Error(), "fixture-private") {
				t.Fatalf("target leaked or accepted: %q %v", out, err)
			}
		}
		out, err := expand(ctx, config(t, schema, "maa_fixture", "options='-c session_replication_role=replica'"), schema)
		denied(t, out, err, "announcement_requires_origin_session")
		cancelled, stop := context.WithCancel(ctx)
		stop()
		out, err = expand(cancelled, path, schema)
		denied(t, out, err, "超时或已取消")
		// The first schema cannot borrow a missing table from later path entries.
		exec(t, `CREATE SCHEMA scope_announcement_missing; ALTER TABLE gva_announcement_reads SET SCHEMA scope_announcement_missing`)
		out, err = expand(ctx, config(t, schema+",scope_announcement_missing", "maa_fixture", ""), schema)
		denied(t, out, err, "incomplete_announcement_schema")
		exec(t, `ALTER TABLE scope_announcement_missing.gva_announcement_reads SET SCHEMA `+schema)
		out, err = expand(ctx, config(t, "pg_temp,"+schema, "maa_fixture", ""), schema)
		denied(t, out, err, "未初始化")
		// Explicit READ WRITE and RC override inherited defaults for this protected command.
		out, err = expand(ctx, config(t, schema, "maa_fixture", "default_transaction_isolation='repeatable read' default_transaction_read_only=on"), schema)
		applied(t, out, err, schema, true)
	})
	for index, tc := range []struct {
		name, change string
		organization bool
	}{
		{"organization absent", "", false},
		{"missing authority metadata", `ALTER TABLE sys_authorities DROP COLUMN data_scope`, true},
		{"missing announcement PK", `ALTER TABLE gva_announcements_info DROP CONSTRAINT gva_announcements_info_pkey`, true},
		{"small reader key", `ALTER TABLE gva_announcement_reads ALTER COLUMN user_id TYPE integer`, true},
		{"nullable reader", `ALTER TABLE gva_announcement_reads ALTER COLUMN user_id DROP NOT NULL`, true},
		{"nullable parent", `ALTER TABLE gva_announcement_reads ALTER COLUMN announcement_id DROP NOT NULL`, true},
		{"nonnullable publisher", `DELETE FROM gva_announcements_info WHERE user_id IS NULL; ALTER TABLE gva_announcements_info ALTER COLUMN user_id SET NOT NULL`, true},
		{"missing read unique", `DROP INDEX idx_announcement_user_read`, true},
		{"partial read unique", `DROP INDEX idx_announcement_user_read; CREATE UNIQUE INDEX idx_announcement_user_read ON gva_announcement_reads(user_id,announcement_id) WHERE deleted_at IS NULL`, true},
		{"reversed read unique", `DROP INDEX idx_announcement_user_read; CREATE UNIQUE INDEX idx_announcement_user_read ON gva_announcement_reads(announcement_id,user_id)`, true},
		{"missing department target key", `ALTER TABLE sys_departments DROP CONSTRAINT sys_departments_tenant_id_id_key CASCADE`, true},
		{"view", `ALTER TABLE gva_announcements_info RENAME TO fixture_old; CREATE VIEW gva_announcements_info AS SELECT * FROM fixture_old`, true},
		{"ordinary inheritance", `CREATE TABLE fixture_child () INHERITS(gva_announcements_info)`, true},
		{"partition root", `ALTER TABLE gva_announcements_info RENAME TO fixture_old; CREATE TABLE gva_announcements_info (LIKE fixture_old INCLUDING ALL) PARTITION BY RANGE(id); CREATE TABLE fixture_part PARTITION OF gva_announcements_info FOR VALUES FROM(0) TO(100)`, true},
		{"partition slice", `ALTER TABLE gva_announcements_info RENAME TO fixture_old; CREATE TABLE fixture_parent (LIKE fixture_old INCLUDING ALL) PARTITION BY RANGE(id); CREATE TABLE gva_announcements_info PARTITION OF fixture_parent FOR VALUES FROM(0) TO(100)`, true},
		{"partial creator", `ALTER TABLE gva_announcements_info ADD COLUMN created_by bigint`, true},
		{"reserved index name table", `CREATE TABLE uq_gva_announcements_tenant_id(id bigint)`, true},
		{"reserved constraint elsewhere", `CREATE TABLE fixture_collision(id bigint CONSTRAINT ck_gva_announcements_creator_tenant CHECK(id>0))`, true},
		{"enabled write hook", `CREATE FUNCTION fixture_hook() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$; CREATE TRIGGER fixture_hook BEFORE INSERT ON gva_announcement_reads FOR EACH ROW EXECUTE FUNCTION fixture_hook()`, true},
		{"replica only hook", `CREATE FUNCTION fixture_hook() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$; CREATE TRIGGER fixture_hook BEFORE INSERT ON sys_departments FOR EACH ROW EXECUTE FUNCTION fixture_hook(); ALTER TABLE sys_departments ENABLE REPLICA TRIGGER fixture_hook`, true},
		{"enabled rule", `CREATE RULE fixture_rule AS ON UPDATE TO gva_announcements_info DO ALSO NOTIFY fixture_channel`, true},
		{"whole row index", `CREATE INDEX fixture_row ON gva_announcements_info ((pg_catalog.hash_record(gva_announcements_info)))`, true},
		{"whole row check", `CREATE FUNCTION fixture_whole(gva_announcements_info) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$ SELECT ($1).id>0 $$; ALTER TABLE gva_announcements_info ADD CHECK(fixture_whole(gva_announcements_info))`, true},
		{"nonimmutable builtin check", `ALTER TABLE gva_announcements_info ADD CHECK(deleted_at < TIMESTAMP '2100-01-01')`, true},
	} {
		t.Run("unsafe legacy "+tc.name, func(t *testing.T) {
			schema := fmt.Sprintf("scope_announcement_expand_unsafe_%d", index)
			path := fixture(t, schema, tc.organization)
			if tc.change != "" {
				exec(t, tc.change)
			}
			before := catalogFingerprint(t)
			out, err := expand(ctx, path, schema)
			if !errors.Is(err, ErrUnsafeAnnouncementExpansion) || len(out) != 0 {
				t.Fatalf("unsafe structure accepted: %q %v", out, err)
			}
			if catalogFingerprint(t) != before {
				t.Fatal("rejected expansion changed catalog or business data")
			}
		})
	}
	for index, tc := range []struct{ name, change string }{
		{"tenant default", `ALTER TABLE gva_announcements_info ALTER COLUMN tenant_id SET DEFAULT 0`},
		{"department default", `ALTER TABLE gva_announcements_info ALTER COLUMN department_id SET DEFAULT 1`},
		{"creator nonnull", `TRUNCATE gva_announcement_reads,gva_announcements_info; ALTER TABLE gva_announcements_info ALTER COLUMN created_by SET NOT NULL`},
		{"read tenant type", `ALTER TABLE gva_announcement_reads DROP CONSTRAINT fk_gva_announcement_reads_tenant_announcement, DROP CONSTRAINT fk_gva_announcement_reads_tenant_user; ALTER TABLE gva_announcement_reads ALTER COLUMN tenant_id TYPE integer`},
		{"creator generated", `ALTER TABLE gva_announcements_info DROP COLUMN created_by CASCADE; ALTER TABLE gva_announcements_info ADD COLUMN created_by bigint GENERATED ALWAYS AS (user_id) STORED`},
		{"creator identity", `TRUNCATE gva_announcement_reads,gva_announcements_info; ALTER TABLE gva_announcements_info ALTER COLUMN created_by SET NOT NULL; ALTER TABLE gva_announcements_info ALTER COLUMN created_by ADD GENERATED BY DEFAULT AS IDENTITY`},
		{"missing query index", `DROP INDEX idx_gva_announcements_tenant_department_id`},
		{"wrong query index order", `DROP INDEX idx_gva_announcements_tenant_department_id; CREATE INDEX idx_gva_announcements_tenant_department_id ON gva_announcements_info(department_id,tenant_id,id)`},
		{"index include", `DROP INDEX idx_gva_announcement_reads_tenant_announcement; CREATE INDEX idx_gva_announcement_reads_tenant_announcement ON gva_announcement_reads(tenant_id) INCLUDE(announcement_id)`},
		{"index descending", `DROP INDEX idx_gva_announcement_reads_tenant_announcement; CREATE INDEX idx_gva_announcement_reads_tenant_announcement ON gva_announcement_reads(tenant_id,announcement_id DESC)`},
		{"index predicate", `DROP INDEX idx_gva_announcement_reads_tenant_announcement; CREATE INDEX idx_gva_announcement_reads_tenant_announcement ON gva_announcement_reads(tenant_id,announcement_id) WHERE tenant_id IS NOT NULL`},
		{"index hash", `DROP INDEX idx_gva_announcement_reads_tenant_announcement; CREATE INDEX idx_gva_announcement_reads_tenant_announcement ON gva_announcement_reads USING hash(tenant_id)`},
		{"unvalidated creator fk", `ALTER TABLE gva_announcements_info DROP CONSTRAINT fk_gva_announcements_tenant_creator; ALTER TABLE gva_announcements_info ADD CONSTRAINT fk_gva_announcements_tenant_creator FOREIGN KEY(tenant_id,created_by) REFERENCES sys_users(tenant_id,id) ON DELETE RESTRICT NOT VALID`},
		{"deferrable parent fk", `ALTER TABLE gva_announcement_reads ALTER CONSTRAINT fk_gva_announcement_reads_tenant_announcement DEFERRABLE INITIALLY DEFERRED`},
		{"wrong department match", `ALTER TABLE gva_announcements_info DROP CONSTRAINT fk_gva_announcements_tenant_department; ALTER TABLE gva_announcements_info ADD CONSTRAINT fk_gva_announcements_tenant_department FOREIGN KEY(tenant_id,department_id) REFERENCES sys_departments(tenant_id,id) MATCH SIMPLE ON DELETE RESTRICT`},
		{"cascade reader fk", `ALTER TABLE gva_announcement_reads DROP CONSTRAINT fk_gva_announcement_reads_tenant_user; ALTER TABLE gva_announcement_reads ADD CONSTRAINT fk_gva_announcement_reads_tenant_user FOREIGN KEY(tenant_id,user_id) REFERENCES sys_users(tenant_id,id) ON DELETE CASCADE`},
		{"disabled read RI", `ALTER TABLE gva_announcement_reads DISABLE TRIGGER ALL`},
		{"disabled parent RI", `ALTER TABLE sys_users DISABLE TRIGGER ALL`},
		{"replica RI", `DO $$DECLARE n text; BEGIN SELECT tgname INTO n FROM pg_trigger WHERE tgrelid='gva_announcements_info'::regclass AND tgconstraint=(SELECT oid FROM pg_constraint WHERE conrelid='gva_announcements_info'::regclass AND conname='fk_gva_announcements_tenant_creator') LIMIT 1; EXECUTE format('ALTER TABLE gva_announcements_info ENABLE REPLICA TRIGGER %I',n); END$$`},
		{"missing creator check", `ALTER TABLE gva_announcements_info DROP CONSTRAINT ck_gva_announcements_creator_tenant`},
		{"weakened creator check", `ALTER TABLE gva_announcements_info DROP CONSTRAINT ck_gva_announcements_creator_tenant; ALTER TABLE gva_announcements_info ADD CONSTRAINT ck_gva_announcements_creator_tenant CHECK(created_by IS NULL OR tenant_id IS NULL)`},
		{"unvalidated creator check", `ALTER TABLE gva_announcements_info DROP CONSTRAINT ck_gva_announcements_creator_tenant; ALTER TABLE gva_announcements_info ADD CONSTRAINT ck_gva_announcements_creator_tenant CHECK(created_by IS NULL OR tenant_id IS NOT NULL) NOT VALID`},
		{"noinherit creator check", `ALTER TABLE gva_announcements_info DROP CONSTRAINT ck_gva_announcements_creator_tenant; ALTER TABLE gva_announcements_info ADD CONSTRAINT ck_gva_announcements_creator_tenant CHECK(created_by IS NULL OR tenant_id IS NOT NULL) NO INHERIT`},
		{"additional ownership check", `ALTER TABLE gva_announcements_info ADD CHECK(tenant_id IS NOT NULL) NOT VALID`},
		{"additional ownership FK", `ALTER TABLE gva_announcements_info ADD CONSTRAINT fixture_extra FOREIGN KEY(tenant_id,user_id) REFERENCES sys_users(tenant_id,id) MATCH FULL NOT VALID`},
		{"additional ownership unique", `CREATE UNIQUE INDEX fixture_unique ON gva_announcements_info(tenant_id,id) NULLS NOT DISTINCT`},
		{"additional ownership hash", `CREATE INDEX fixture_hash ON gva_announcements_info USING hash(created_by)`},
		{"additional ownership expression", `CREATE INDEX fixture_expr ON gva_announcements_info((coalesce(created_by,0)))`},
		{"additional ownership predicate", `CREATE INDEX fixture_partial ON gva_announcement_reads(id) WHERE tenant_id IS NULL`},
	} {
		t.Run("drift "+tc.name, func(t *testing.T) {
			schema := fmt.Sprintf("scope_announcement_expand_drift_%d", index)
			path := fixture(t, schema, true)
			out, err := expand(ctx, path, schema)
			applied(t, out, err, schema, true)
			exec(t, tc.change)
			before := catalogFingerprint(t)
			out, err = expand(ctx, path, schema)
			if !errors.Is(err, ErrUnsafeAnnouncementExpansion) || len(out) != 0 {
				t.Fatalf("drift accepted: %q %v", out, err)
			}
			if catalogFingerprint(t) != before {
				t.Fatal("rejected drift changed catalog or business data")
			}
		})
	}

	t.Run("ordinary query indexes and immutable legacy checks remain supported", func(t *testing.T) {
		const schema = "scope_announcement_expand_ordinary"
		path := fixture(t, schema, true)
		exec(t, `ALTER TABLE gva_announcements_info ADD CHECK(id>0 AND (user_id IS NULL OR user_id>=0)); CREATE INDEX fixture_title ON gva_announcements_info(title)`)
		out, err := expand(ctx, path, schema)
		applied(t, out, err, schema, true)
		exec(t, `CREATE INDEX fixture_creator ON gva_announcements_info(created_by,id); CREATE INDEX fixture_reader ON gva_announcement_reads(user_id,tenant_id)`)
		out, err = expand(ctx, path, schema)
		applied(t, out, err, schema, false)
	})

	t.Run("late DDL failure rolls back both tables constraints and indexes", func(t *testing.T) {
		const schema = "scope_announcement_expand_rollback"
		path := fixture(t, schema, true)
		exec(t, `CREATE FUNCTION fixture_reject_index() RETURNS event_trigger LANGUAGE plpgsql AS $$ BEGIN
			IF current_schema()='scope_announcement_expand_rollback' AND EXISTS(SELECT 1 FROM pg_event_trigger_ddl_commands() WHERE object_identity='scope_announcement_expand_rollback.idx_gva_announcement_reads_tenant_user_announcement') THEN
				RAISE EXCEPTION 'fixture-private-late-ddl' USING ERRCODE='23514';
			END IF; END $$;
			CREATE EVENT TRIGGER fixture_announcement_index_rejection ON ddl_command_end WHEN TAG IN ('CREATE INDEX') EXECUTE FUNCTION fixture_reject_index()`)
		defer exec(t, `DROP EVENT TRIGGER fixture_announcement_index_rejection`)
		out, err := expand(ctx, path, schema)
		denied(t, out, err, "SQLSTATE 23514")
		if strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("DDL error leaked payload")
		}
		var artifacts int
		if err := pool.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM pg_attribute WHERE attrelid IN ('gva_announcements_info'::regclass,'gva_announcement_reads'::regclass) AND attname IN ('tenant_id','department_id','created_by'))+
			(SELECT count(*) FROM pg_constraint WHERE connamespace=current_schema()::regnamespace AND (conname LIKE 'fk_gva_announ%' OR conname='ck_gva_announcements_creator_tenant'))+
			(SELECT count(*) FROM pg_class WHERE relnamespace=current_schema()::regnamespace AND (relname='uq_gva_announcements_tenant_id' OR relname LIKE 'idx_gva_announ%'))`).Scan(&artifacts); err != nil || artifacts != 0 {
			t.Fatalf("DDL artifacts survived rollback: %d %v", artifacts, err)
		}
	})

	t.Run("select only role cannot report a successful expansion", func(t *testing.T) {
		const schema = "scope_announcement_expand_reader"
		path := fixture(t, schema, true)
		exec(t, `CREATE ROLE maa_announcement_expansion_reader LOGIN; GRANT USAGE ON SCHEMA scope_announcement_expand_reader TO maa_announcement_expansion_reader; GRANT SELECT ON ALL TABLES IN SCHEMA scope_announcement_expand_reader TO maa_announcement_expansion_reader`)
		reader := config(t, schema, "maa_announcement_expansion_reader", "")
		out, err := expand(ctx, reader, schema)
		denied(t, out, err, "SQLSTATE 42501")
		out, err = expand(ctx, path, schema)
		applied(t, out, err, schema, true)
		out, err = expand(ctx, reader, schema)
		denied(t, out, err, "SQLSTATE 42501")
	})

	t.Run("forced RLS cannot hide rows from protected DDL validation", func(t *testing.T) {
		const schema = "scope_announcement_expand_rls"
		path := fixture(t, schema, true)
		exec(t, `CREATE ROLE maa_announcement_expansion_owner LOGIN;
GRANT USAGE,CREATE ON SCHEMA scope_announcement_expand_rls TO maa_announcement_expansion_owner;
GRANT ALL ON ALL TABLES IN SCHEMA scope_announcement_expand_rls TO maa_announcement_expansion_owner;
ALTER TABLE gva_announcements_info OWNER TO maa_announcement_expansion_owner;
ALTER TABLE gva_announcement_reads OWNER TO maa_announcement_expansion_owner;
ALTER TABLE gva_announcements_info ENABLE ROW LEVEL SECURITY;
ALTER TABLE gva_announcements_info FORCE ROW LEVEL SECURITY;
CREATE POLICY fixture_hidden ON gva_announcements_info USING(false) WITH CHECK(false)`)
		before := catalogFingerprint(t)
		out, err := expand(ctx, config(t, schema, "maa_announcement_expansion_owner", ""), schema)
		denied(t, out, err, "SQLSTATE 42501")
		if catalogFingerprint(t) != before {
			t.Fatal("forced RLS rejection left DDL artifacts")
		}
		out, err = expand(ctx, path, schema)
		applied(t, out, err, schema, true)
	})

	t.Run("lock timeout is bounded and retry remains atomic", func(t *testing.T) {
		const schema = "scope_announcement_expand_timeout"
		path := fixture(t, schema, true)
		before := catalogFingerprint(t)
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, `LOCK TABLE gva_announcement_reads IN ACCESS SHARE MODE`); err != nil {
			t.Fatal(err)
		}
		callCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		started := time.Now()
		out, err := expand(callCtx, path, schema)
		denied(t, out, err, "SQLSTATE 55P03")
		if time.Since(started) > 6*time.Second {
			t.Fatal("lock timeout exceeded its bound")
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if catalogFingerprint(t) != before {
			t.Fatal("lock timeout left DDL artifacts")
		}
		out, err = expand(ctx, path, schema)
		applied(t, out, err, schema, true)
	})

	type outcome struct {
		output []byte
		err    error
	}
	blockedExpansion := func(t *testing.T, path, schema, lock string, action func(*sql.Tx, context.CancelFunc)) outcome {
		t.Helper()
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var blocker int
		if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blocker); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, lock); err != nil {
			t.Fatal(err)
		}
		callCtx, stop := context.WithTimeout(ctx, 6*time.Second)
		defer stop()
		done := make(chan outcome, 1)
		go func() { output, err := expand(callCtx, path, schema); done <- outcome{output, err} }()
		consumed := false
		defer func() {
			stop()
			tx.Rollback()
			if !consumed {
				<-done
			}
		}()
		observer := stdlib.OpenDB(*cfg)
		observer.SetMaxOpenConns(1)
		defer observer.Close()
		barrierCtx, stopBarrier := context.WithTimeout(callCtx, 2*time.Second)
		defer stopBarrier()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			var blocked bool
			if err := observer.QueryRowContext(barrierCtx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='maa_announcement_expand_fixture' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			if blocked {
				break
			}
			select {
			case result := <-done:
				consumed = true
				t.Fatalf("expansion ended before exact lock barrier: %v", result.err)
			case <-barrierCtx.Done():
				t.Fatal("expansion did not reach exact lock barrier")
			case <-ticker.C:
			}
		}
		action(tx, stop)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		result := <-done
		consumed = true
		return result
	}
	t.Run("concurrent commands share the migration lock", func(t *testing.T) {
		const schema = "scope_announcement_expand_busy"
		path := fixture(t, schema, true)
		result := blockedExpansion(t, path, schema, `LOCK TABLE gva_announcements_info IN ACCESS SHARE MODE`, func(_ *sql.Tx, _ context.CancelFunc) {
			out, err := expand(ctx, path, schema)
			if !errors.Is(err, ErrMigrationBusy) || len(out) != 0 {
				t.Fatalf("second command bypassed migration lock: %q %v", out, err)
			}
		})
		applied(t, result.output, result.err, schema, true)
	})
	for _, expanded := range []bool{false, true} {
		t.Run(fmt.Sprintf("repeatable read default rechecks after locks expanded=%t", expanded), func(t *testing.T) {
			schema := fmt.Sprintf("scope_announcement_expand_rr_%t", expanded)
			path := fixture(t, schema, true)
			if expanded {
				out, err := expand(ctx, path, schema)
				applied(t, out, err, schema, true)
			}
			path = config(t, schema, "maa_fixture", "default_transaction_isolation='repeatable read'")
			result := blockedExpansion(t, path, schema, `LOCK TABLE sys_users IN ACCESS EXCLUSIVE MODE`, func(tx *sql.Tx, _ context.CancelFunc) {
				if _, err := tx.ExecContext(ctx, `ALTER TABLE gva_announcement_reads ALTER COLUMN user_id DROP NOT NULL`); err != nil {
					t.Fatal(err)
				}
			})
			denied(t, result.output, result.err, "unsafe_announcement_legacy_structure")
		})
	}
	t.Run("no op rechecks parent RI mode after a dependency lock wait", func(t *testing.T) {
		const schema = "scope_announcement_expand_parent_ri"
		path := fixture(t, schema, true)
		out, err := expand(ctx, path, schema)
		applied(t, out, err, schema, true)
		result := blockedExpansion(t, path, schema, `LOCK TABLE sys_users IN SHARE ROW EXCLUSIVE MODE`, func(tx *sql.Tx, _ context.CancelFunc) {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE sys_users DISABLE TRIGGER ALL`); err != nil {
				t.Fatal(err)
			}
		})
		denied(t, result.output, result.err, "partial_announcement_expansion")
	})
	t.Run("cancellation while blocked releases locks and permits retry", func(t *testing.T) {
		const schema = "scope_announcement_expand_cancel"
		path := fixture(t, schema, true)
		result := blockedExpansion(t, path, schema, `LOCK TABLE gva_announcement_reads IN ACCESS SHARE MODE`, func(_ *sql.Tx, stop context.CancelFunc) { stop() })
		denied(t, result.output, result.err, "超时或已取消")
		out, err := expand(ctx, path, schema)
		applied(t, out, err, schema, true)
	})

	t.Run("atomic expansion preserves history plan and legacy NULL writes", func(t *testing.T) {
		const schema = "scope_announcement_expand_main"
		path := fixture(t, schema, true)
		beforePlan, err := invoke(ctx, path, "plan", "--module", "announcement")
		if err != nil {
			t.Fatal(err)
		}
		fingerprint := func() string {
			t.Helper()
			var result string
			if err := pool.QueryRowContext(ctx, `SELECT jsonb_build_array(
(SELECT jsonb_agg(to_jsonb(a)-'tenant_id'-'department_id'-'created_by' ORDER BY id) FROM gva_announcements_info a),
(SELECT jsonb_agg(to_jsonb(r)-'tenant_id' ORDER BY id) FROM gva_announcement_reads r))::text`).Scan(&result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		before := fingerprint()
		out, err := expand(ctx, path, schema)
		applied(t, out, err, schema, true)
		if fingerprint() != before {
			t.Fatal("DDL changed existing business data")
		}
		afterPlan, err := invoke(ctx, path, "plan", "--module", "announcement")
		if err != nil || !bytes.Equal(afterPlan, beforePlan) || bytes.Contains(afterPlan, []byte("tenantSchema")) {
			t.Fatalf("R32 plan contract changed: %s %v", afterPlan, err)
		}
		var assigned int
		if err := pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM gva_announcements_info WHERE tenant_id IS NOT NULL OR department_id IS NOT NULL OR created_by IS NOT NULL)+(SELECT count(tenant_id) FROM gva_announcement_reads)`).Scan(&assigned); err != nil || assigned != 0 {
			t.Fatalf("history assigned: %d %v", assigned, err)
		}
		exec(t, `INSERT INTO gva_announcements_info (id,user_id,title) VALUES (13,NULL,'new legacy');
INSERT INTO gva_announcement_reads (id,user_id,announcement_id) VALUES (23,2,13);
UPDATE gva_announcements_info SET user_id=404 WHERE id=13;
INSERT INTO gva_announcement_reads (id,user_id,announcement_id) VALUES (24,2,10) ON CONFLICT(user_id,announcement_id) DO NOTHING`)
		out, err = expand(ctx, path, schema)
		applied(t, out, err, schema, false)
		if err := pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM gva_announcements_info WHERE tenant_id IS NOT NULL OR department_id IS NOT NULL OR created_by IS NOT NULL)+(SELECT count(tenant_id) FROM gva_announcement_reads)`).Scan(&assigned); err != nil || assigned != 0 {
			t.Fatalf("legacy write assigned: %d %v", assigned, err)
		}
	})
}
