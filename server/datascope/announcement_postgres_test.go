package datascope

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestAnnouncementPlanPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run datascope/verify-postgres.sh with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	cfg.RuntimeParams["search_path"] = "scope_announcement_plan"
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	exec := func(query string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scope_announcement_plan;
 CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer);
 CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
 INSERT INTO sys_users VALUES (1,NULL,1),(2,CURRENT_TIMESTAMP,1),(3,NULL,2),(4,NULL,NULL),
 (5,NULL,1),(6,NULL,1),(7,NULL,1),(8,NULL,1),(9,NULL,1),(10,NULL,1),(11,NULL,1),(12,NULL,1);
 INSERT INTO sys_authorities VALUES (888,NULL);
 CREATE TABLE gva_announcements_info (id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz);
 CREATE TABLE gva_announcement_reads (id bigint PRIMARY KEY, user_id bigint, announcement_id bigint, deleted_at timestamptz);
 INSERT INTO gva_announcements_info VALUES (10,1,NULL),(11,404,NULL),(12,0,CURRENT_TIMESTAMP),
 (13,NULL,NULL),(14,0,NULL),(15,-1,NULL),(16,2,NULL),(17,3,NULL),(18,4,NULL),
 (19,5,NULL),(20,6,NULL),(21,7,NULL),(22,8,NULL),(23,9,NULL),(24,10,NULL),(25,11,NULL),(26,12,NULL);
 INSERT INTO gva_announcement_reads SELECT id,user_id,10,deleted_at FROM gva_announcements_info;
 UPDATE gva_announcement_reads SET announcement_id=11 WHERE id=10;
 INSERT INTO gva_announcement_reads VALUES (30,1,NULL,NULL),(31,1,0,NULL),(32,1,-1,NULL),(33,1,404,NULL),(34,1,12,NULL)`)
	writeConfig := func(user, searchPath string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		content := fmt.Sprintf("system:\n  db-type: pgsql\npgsql:\n  path: 127.0.0.1\n  port: '5432'\n  db-name: maa_datascope_test\n  username: %s\n  config: sslmode=disable application_name=r32_announcement_plan_fixture search_path=%s\n", user, searchPath)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	configPath := writeConfig("maa_fixture", "scope_announcement_plan")
	invoke := func(callCtx context.Context, path string, args ...string) ([]byte, error) {
		var output bytes.Buffer
		err := Run(callCtx, append([]string{"plan", "--config", path}, args...), &output)
		return output.Bytes(), err
	}
	run := func(t *testing.T, path string, args ...string) map[string]json.RawMessage {
		t.Helper()
		output, err := invoke(ctx, path, args...)
		if err != nil {
			t.Fatalf("read-only plan: %v", err)
		}
		var report map[string]json.RawMessage
		if err := json.Unmarshal(output, &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	check := func(t *testing.T, report map[string]json.RawMessage, expected string) {
		t.Helper()
		var got, want any
		if err := json.Unmarshal(report["announcement"], &got); err != nil {
			t.Fatalf("missing announcement report: %v", err)
		}
		if err := json.Unmarshal([]byte(expected), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("announcement: got %s, want %s", report["announcement"], expected)
		}
		for _, key := range []string{"schedule", "smartDraft"} {
			if _, ok := report[key]; ok {
				t.Fatalf("announcement plan also scanned %s", key)
			}
		}
		for _, forbidden := range []string{"owner_mismatch", "tenantSchema", "backfill", "readiness", "fixture-private"} {
			if strings.Contains(string(report["announcement"]), forbidden) {
				t.Fatalf("unexpected report field: %s", forbidden)
			}
		}
	}
	legacy := `{"schema":"available","announcements":{"total":17,"softDeleted":1,"currentPublisherValid":0,"publisherIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":2,"organization_unverified":9}},"reads":{"total":22,"softDeleted":1,"currentReaderValid":0,"readerIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":2,"organization_unverified":14},"parentValid":16,"parentIssues":{"invalid_announcement_id":3,"missing_announcement":1,"deleted_announcement":1}}}`
	t.Run("legacy current accounts and independent parents without private columns", func(t *testing.T) {
		check(t, run(t, configPath, "--module", "announcement"), legacy)
	})
	exec(`ALTER TABLE sys_users ADD COLUMN tenant_id bigint, ADD COLUMN primary_department_id bigint;
 ALTER TABLE sys_authorities ADD COLUMN data_scope text;
 UPDATE sys_authorities SET data_scope='all';
 CREATE TABLE sys_tenants (id bigint PRIMARY KEY, code text, status text, is_default boolean);
 CREATE TABLE sys_departments (id bigint PRIMARY KEY, tenant_id bigint, code text, status text, parent_id bigint, path text);
 CREATE TABLE sys_user_departments (tenant_id bigint, user_id bigint, department_id bigint, is_primary boolean);
 INSERT INTO sys_tenants VALUES (100,'default','active',true),(200,'peer','active',false),(300,'disabled','disabled',false);
 INSERT INTO sys_departments VALUES (1000,100,'root','active',NULL,'/'),(1001,100,'child','disabled',1000,'/1000/'),(2000,200,'root','active',NULL,'/'),(3000,300,'root','active',NULL,'/');
 UPDATE sys_users SET tenant_id=100,primary_department_id=1000 WHERE id IN (1,6,7,12);
 UPDATE sys_users SET tenant_id=100,primary_department_id=1001 WHERE id=8;
 UPDATE sys_users SET tenant_id=100,primary_department_id=2000 WHERE id=9;
 UPDATE sys_users SET tenant_id=200,primary_department_id=2000 WHERE id=10;
 UPDATE sys_users SET tenant_id=300,primary_department_id=3000 WHERE id=11;
 INSERT INTO sys_user_departments VALUES (100,1,1000,true),(100,7,1001,true),(100,8,1001,true),(100,9,2000,true),(200,10,2000,true),(300,11,3000,true),(100,12,1000,true),(100,12,1000,true)`)
	ready := `{"schema":"available","announcements":{"total":17,"softDeleted":1,"currentPublisherValid":2,"publisherIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":2,"unassigned_organization":1,"missing_primary_membership":1,"conflicting_organization":3,"inactive_organization":2}},"reads":{"total":22,"softDeleted":1,"currentReaderValid":7,"readerIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":2,"unassigned_organization":1,"missing_primary_membership":1,"conflicting_organization":3,"inactive_organization":2},"parentValid":16,"parentIssues":{"invalid_announcement_id":3,"missing_announcement":1,"deleted_announcement":1}}}`
	t.Run("ready current organizations do not establish historical ownership", func(t *testing.T) {
		check(t, run(t, configPath, "--module", "announcement"), ready)
	})

	// Reused catalog guards must withhold counts for incomplete or unsafe shapes.
	for _, table := range []string{"gva_announcements_info", "gva_announcement_reads"} {
		columns := []string{"id", "user_id", "deleted_at"}
		if table == "gva_announcement_reads" {
			columns = append(columns, "announcement_id")
		}
		for _, column := range columns {
			t.Run("missing "+table+" "+column, func(t *testing.T) {
				exec(fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO fixture_missing", table, column))
				defer exec(fmt.Sprintf("ALTER TABLE %s RENAME COLUMN fixture_missing TO %s", table, column))
				check(t, run(t, configPath, "--module", "announcement"), `{"schema":"partial"}`)
			})
		}
		t.Run("missing table "+table, func(t *testing.T) {
			exec("ALTER TABLE " + table + " RENAME TO fixture_missing")
			defer exec("ALTER TABLE fixture_missing RENAME TO " + table)
			check(t, run(t, configPath, "--module", "announcement"), `{"schema":"partial"}`)
		})
	}
	for _, table := range []string{"gva_announcements_info", "gva_announcement_reads", "sys_users"} {
		for _, tc := range []struct{ name, change, restore string }{
			{"missing primary key", "ALTER TABLE " + table + " DROP CONSTRAINT " + table + "_pkey", "ALTER TABLE " + table + " ADD PRIMARY KEY(id)"},
			{"wrong primary key", "ALTER TABLE " + table + " DROP CONSTRAINT " + table + "_pkey; ALTER TABLE " + table + " ADD COLUMN fixture_key bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY", "ALTER TABLE " + table + " DROP COLUMN fixture_key; ALTER TABLE " + table + " ADD PRIMARY KEY(id)"},
			{"composite primary key", "ALTER TABLE " + table + " DROP CONSTRAINT " + table + "_pkey; ALTER TABLE " + table + " ADD COLUMN fixture_key bigint DEFAULT 1; ALTER TABLE " + table + " ADD PRIMARY KEY(id,fixture_key)", "ALTER TABLE " + table + " DROP COLUMN fixture_key; ALTER TABLE " + table + " ADD PRIMARY KEY(id)"},
			{"ordinary inheritance", "CREATE TABLE fixture_child () INHERITS (" + table + ")", "DROP TABLE fixture_child"},
			{"view", "ALTER TABLE " + table + " RENAME TO fixture_original; CREATE VIEW " + table + " AS SELECT * FROM fixture_original", "DROP VIEW " + table + "; ALTER TABLE fixture_original RENAME TO " + table},
		} {
			t.Run(table+" "+tc.name, func(t *testing.T) {
				exec(tc.change)
				defer exec(tc.restore)
				check(t, run(t, configPath, "--module", "announcement"), `{"schema":"partial"}`)
			})
		}
	}
	t.Run("missing account enable", func(t *testing.T) {
		exec("ALTER TABLE sys_users RENAME COLUMN enable TO fixture_enable")
		defer exec("ALTER TABLE sys_users RENAME COLUMN fixture_enable TO enable")
		check(t, run(t, configPath, "--module", "announcement"), `{"schema":"partial"}`)
	})
	for _, tc := range []struct{ name, change, restore string }{
		{"missing organization table", "ALTER TABLE sys_user_departments RENAME TO fixture_memberships", "ALTER TABLE fixture_memberships RENAME TO sys_user_departments"},
		{"missing organization column", "ALTER TABLE sys_user_departments RENAME COLUMN is_primary TO fixture_primary", "ALTER TABLE sys_user_departments RENAME COLUMN fixture_primary TO is_primary"},
		{"missing organization key", "ALTER TABLE sys_departments DROP CONSTRAINT sys_departments_pkey", "ALTER TABLE sys_departments ADD PRIMARY KEY(id)"},
		{"unsafe organization inheritance", "CREATE TABLE fixture_department_child () INHERITS (sys_departments)", "DROP TABLE fixture_department_child"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(tc.change)
			defer exec(tc.restore)
			report := run(t, configPath, "--module", "announcement")
			check(t, report, legacy)
			if string(report["schema"]) != `"partial"` {
				t.Fatal("incomplete organization was presented as ready")
			}
		})
	}
	t.Run("declarative partitions preserve exact counts", func(t *testing.T) {
		for _, table := range []string{"gva_announcements_info", "gva_announcement_reads", "sys_users"} {
			exec("ALTER TABLE " + table + " RENAME TO " + table + "_original; CREATE TABLE " + table + " (LIKE " + table + "_original INCLUDING ALL) PARTITION BY RANGE(id); CREATE TABLE " + table + "_partition PARTITION OF " + table + " DEFAULT; INSERT INTO " + table + " SELECT * FROM " + table + "_original")
		}
		defer func() {
			for _, table := range []string{"gva_announcements_info", "gva_announcement_reads", "sys_users"} {
				exec("DROP TABLE " + table + " CASCADE; ALTER TABLE " + table + "_original RENAME TO " + table)
			}
		}()
		check(t, run(t, configPath, "--module", "announcement"), ready)
	})
	t.Run("empty available tables have explicit zero counts", func(t *testing.T) {
		exec(`ALTER TABLE gva_announcements_info RENAME TO fixture_announcements; ALTER TABLE gva_announcement_reads RENAME TO fixture_reads;
   CREATE TABLE gva_announcements_info (LIKE fixture_announcements INCLUDING ALL); CREATE TABLE gva_announcement_reads (LIKE fixture_reads INCLUDING ALL)`)
		defer exec(`DROP TABLE gva_announcements_info,gva_announcement_reads; ALTER TABLE fixture_announcements RENAME TO gva_announcements_info; ALTER TABLE fixture_reads RENAME TO gva_announcement_reads`)
		check(t, run(t, configPath, "--module", "announcement"), `{"schema":"available","announcements":{"total":0,"softDeleted":0,"currentPublisherValid":0,"publisherIssues":{}},"reads":{"total":0,"softDeleted":0,"currentReaderValid":0,"readerIssues":{},"parentValid":0,"parentIssues":{}}}`)
	})
	t.Run("later search path cannot complete absent or partial business tables", func(t *testing.T) {
		// A later schema has complete decoy relations, but cannot supply this module.
		exec(`CREATE SCHEMA scope_announcement_plan_shadow;
   CREATE TABLE scope_announcement_plan_shadow.gva_announcements_info (LIKE gva_announcements_info INCLUDING ALL);
   CREATE TABLE scope_announcement_plan_shadow.gva_announcement_reads (LIKE gva_announcement_reads INCLUDING ALL);
   INSERT INTO scope_announcement_plan_shadow.gva_announcements_info VALUES (999,1,NULL);
   ALTER TABLE gva_announcements_info RENAME TO fixture_announcements; ALTER TABLE gva_announcement_reads RENAME TO fixture_reads`)
		defer exec(`ALTER TABLE fixture_announcements RENAME TO gva_announcements_info; ALTER TABLE fixture_reads RENAME TO gva_announcement_reads; DROP SCHEMA scope_announcement_plan_shadow CASCADE`)
		path := writeConfig("maa_fixture", "scope_announcement_plan,scope_announcement_plan_shadow")
		check(t, run(t, path, "--module", "announcement"), `{"schema":"absent"}`)
		exec(`ALTER TABLE fixture_announcements RENAME TO gva_announcements_info`)
		check(t, run(t, path, "--module", "announcement"), `{"schema":"partial"}`)
		exec(`ALTER TABLE gva_announcements_info RENAME TO fixture_announcements`)
	})
	for _, tc := range []struct{ table, column string }{
		{"sys_users", "id"}, {"sys_users", "deleted_at"}, {"sys_authorities", "authority_id"}, {"sys_authorities", "deleted_at"},
	} {
		t.Run("missing identity prerequisite "+tc.table+" "+tc.column, func(t *testing.T) {
			exec("ALTER TABLE " + tc.table + " RENAME COLUMN " + tc.column + " TO fixture_missing")
			defer exec("ALTER TABLE " + tc.table + " RENAME COLUMN fixture_missing TO " + tc.column)
			output, err := invoke(ctx, configPath, "--module", "announcement")
			if err != ErrUninitializedDatabase || len(output) != 0 {
				t.Fatalf("want existing identity prerequisite and no JSON: %v %q", err, output)
			}
		})
	}
	t.Run("Run session pins schema and pg_temp last with fresh RR RO and RLS off", func(t *testing.T) {
		// Run opens its own fresh connection. Assert its actual session settings at
		// the authorized SQL fixture seam, rather than claiming a precreated temp
		// relation can exist on that new connection.
		exec(`ALTER TABLE sys_authorities RENAME TO fixture_authorities;
   CREATE FUNCTION r32_assert_session(value timestamptz) RETURNS timestamptz LANGUAGE plpgsql VOLATILE AS $$
   BEGIN
    IF current_setting('search_path') <> 'scope_announcement_plan, pg_temp'
     OR current_setting('transaction_isolation') <> 'repeatable read'
     OR current_setting('transaction_read_only') <> 'on'
     OR current_setting('row_security') <> 'off' THEN
     RAISE EXCEPTION 'fixture-private session invariant failed';
    END IF;
    RETURN value;
   END$$;
   CREATE VIEW sys_authorities AS SELECT authority_id,r32_assert_session(deleted_at) AS deleted_at,data_scope FROM fixture_authorities`)
		defer exec(`DROP VIEW sys_authorities; DROP FUNCTION r32_assert_session(timestamptz); ALTER TABLE fixture_authorities RENAME TO sys_authorities`)
		path := writeConfig("maa_fixture", "scope_announcement_plan,pg_temp,public default_transaction_isolation=serializable default_transaction_read_only=off row_security=on")
		check(t, run(t, path, "--module", "announcement"), ready)
		output, err := invoke(ctx, path)
		if err == nil || !strings.Contains(err.Error(), "SQLSTATE P0001") || len(output) != 0 {
			t.Fatalf("fixture assertion must actually execute: %v %q", err, output)
		}
	})
	t.Run("external commit never mixes organization accounts announcements and reads snapshots", func(t *testing.T) {
		before := run(t, configPath, "--module", "announcement")
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var blocker int
		if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blocker); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `LOCK TABLE gva_announcements_info IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		callCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		type outcome struct {
			output []byte
			err    error
		}
		done := make(chan outcome, 1)
		go func() {
			output, err := invoke(callCtx, configPath, "--module", "announcement")
			done <- outcome{output, err}
		}()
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
			if err := observer.QueryRowContext(barrierCtx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='r32_announcement_plan_fixture' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			if blocked {
				break
			}
			select {
			case result := <-done:
				consumed = true
				t.Fatalf("plan finished before exact database lock barrier: %v", result.err)
			case <-barrierCtx.Done():
				t.Fatal("plan did not reach exact database lock barrier")
			case <-ticker.C:
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sys_users VALUES(99,NULL,1,100,1000);
   INSERT INTO sys_user_departments VALUES(100,99,1000,true);
   INSERT INTO gva_announcements_info VALUES(99,99,NULL);
   INSERT INTO gva_announcement_reads VALUES(99,99,99,NULL);
   UPDATE sys_users SET enable=2 WHERE id=1`); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		defer exec(`DELETE FROM gva_announcement_reads WHERE id=99; DELETE FROM gva_announcements_info WHERE id=99;
   DELETE FROM sys_user_departments WHERE user_id=99; DELETE FROM sys_users WHERE id=99; UPDATE sys_users SET enable=1 WHERE id=1`)
		result := <-done
		consumed = true
		if result.err != nil {
			t.Fatal(result.err)
		}
		var during map[string]json.RawMessage
		if err := json.Unmarshal(result.output, &during); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, during) {
			t.Fatalf("mixed precommit snapshot: before %s after %s", before, during)
		}
		check(t, run(t, configPath, "--module", "announcement"), `{"schema":"available","announcements":{"total":18,"softDeleted":1,"currentPublisherValid":2,"publisherIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":3,"unassigned_organization":1,"missing_primary_membership":1,"conflicting_organization":3,"inactive_organization":2}},"reads":{"total":23,"softDeleted":1,"currentReaderValid":2,"readerIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":8,"unassigned_organization":1,"missing_primary_membership":1,"conflicting_organization":3,"inactive_organization":2},"parentValid":17,"parentIssues":{"invalid_announcement_id":3,"missing_announcement":1,"deleted_announcement":1}}}`)
	})
	t.Run("pg_temp first is rejected by the existing target guard", func(t *testing.T) {
		output, err := invoke(ctx, writeConfig("maa_fixture", "pg_temp,scope_announcement_plan,public"), "--module", "announcement")
		if err != ErrUninitializedDatabase || len(output) != 0 {
			t.Fatalf("want existing schema guard and no JSON: %v %q", err, output)
		}
	})
	t.Run("account issue priority and both read dimensions remain independent", func(t *testing.T) {
		exec(`UPDATE sys_users SET enable=2 WHERE id=2;
   INSERT INTO sys_users VALUES(0,NULL,1,100,1000),(-1,NULL,1,100,1000);
   UPDATE gva_announcement_reads SET announcement_id=404 WHERE id IN(11,12)`)
		defer exec(`UPDATE sys_users SET enable=1 WHERE id=2; DELETE FROM sys_users WHERE id IN(0,-1);
   UPDATE gva_announcement_reads SET announcement_id=10 WHERE id IN(11,12)`)
		check(t, run(t, configPath, "--module", "announcement"), strings.Replace(strings.Replace(ready, `"parentValid":16`, `"parentValid":15`, 1), `"missing_announcement":1`, `"missing_announcement":2`, 1))
	})

	exec(`ALTER TABLE gva_announcements_info ADD COLUMN title text DEFAULT 'fixture-private-title',
  ADD COLUMN content text DEFAULT 'fixture-private-content', ADD COLUMN attachments text DEFAULT 'fixture-private-attachment',
  ADD COLUMN status text DEFAULT 'draft', ADD COLUMN tenant_id bigint DEFAULT -7654321, ADD COLUMN department_id bigint DEFAULT -7654321;
  ALTER TABLE gva_announcement_reads ADD COLUMN read_at timestamptz, ADD COLUMN payload text DEFAULT 'fixture-private-payload',
  ADD COLUMN tenant_id bigint DEFAULT -7654321;
  ALTER TABLE sys_users ADD COLUMN private_fixture text DEFAULT 'fixture-private-account';
  CREATE TABLE work_schedules(id bigint PRIMARY KEY,user_id bigint,deleted_at timestamptz);
  CREATE TABLE work_schedule_notifications(id bigint PRIMARY KEY,schedule_id bigint,user_id bigint,deleted_at timestamptz);
  CREATE TABLE smart_drafts(id bigint PRIMARY KEY,user_id bigint,deleted_at timestamptz);
  CREATE ROLE r32_announcement_reader LOGIN;
  GRANT USAGE ON SCHEMA scope_announcement_plan TO r32_announcement_reader;
  GRANT SELECT ON ALL TABLES IN SCHEMA scope_announcement_plan TO r32_announcement_reader;
  REVOKE SELECT ON gva_announcements_info,gva_announcement_reads,sys_users FROM r32_announcement_reader;
  GRANT SELECT(id,user_id,deleted_at) ON gva_announcements_info TO r32_announcement_reader;
  GRANT SELECT(id,user_id,announcement_id,deleted_at) ON gva_announcement_reads TO r32_announcement_reader;
  GRANT SELECT(id,enable,deleted_at,tenant_id,primary_department_id) ON sys_users TO r32_announcement_reader;
  ALTER ROLE r32_announcement_reader SET default_transaction_read_only=on`)
	readerPath := writeConfig("r32_announcement_reader", "scope_announcement_plan")
	t.Run("actual least column SELECT role excludes private content and preserves records", func(t *testing.T) {
		readerCfg := cfg.Copy()
		readerCfg.User = "r32_announcement_reader"
		readerPool := stdlib.OpenDB(*readerCfg)
		defer readerPool.Close()
		for _, query := range []string{
			`SELECT title FROM gva_announcements_info LIMIT 1`, `SELECT content FROM gva_announcements_info LIMIT 1`,
			`SELECT attachments FROM gva_announcements_info LIMIT 1`, `SELECT status FROM gva_announcements_info LIMIT 1`,
			`SELECT read_at FROM gva_announcement_reads LIMIT 1`, `SELECT payload FROM gva_announcement_reads LIMIT 1`,
			`SELECT private_fixture FROM sys_users LIMIT 1`,
		} {
			var value any
			if err := readerPool.QueryRowContext(ctx, query).Scan(&value); err == nil || !strings.Contains(err.Error(), "SQLSTATE 42501") {
				t.Fatalf("fixture private-column denial not effective: %v", err)
			}
		}
		fingerprint := func() string {
			t.Helper()
			var value string
			if err := pool.QueryRowContext(ctx, `SELECT jsonb_build_array(
    (SELECT jsonb_agg(to_jsonb(a) ORDER BY id) FROM gva_announcements_info a),
    (SELECT jsonb_agg(to_jsonb(r) ORDER BY id) FROM gva_announcement_reads r))::text`).Scan(&value); err != nil {
				t.Fatal(err)
			}
			return value
		}
		before := fingerprint()
		check(t, run(t, readerPath, "--module", "announcement"), ready)
		if fingerprint() != before {
			t.Fatal("read-only plan changed business rows")
		}
	})
	for _, tc := range []struct{ name, change, restore string }{
		{"publisher RLS", `ALTER TABLE gva_announcements_info ENABLE ROW LEVEL SECURITY`, `ALTER TABLE gva_announcements_info DISABLE ROW LEVEL SECURITY`},
		{"reader RLS", `ALTER TABLE gva_announcement_reads ENABLE ROW LEVEL SECURITY`, `ALTER TABLE gva_announcement_reads DISABLE ROW LEVEL SECURITY`},
		{"account RLS", `ALTER TABLE sys_users ENABLE ROW LEVEL SECURITY`, `ALTER TABLE sys_users DISABLE ROW LEVEL SECURITY`},
		{"organization RLS", `ALTER TABLE sys_tenants ENABLE ROW LEVEL SECURITY`, `ALTER TABLE sys_tenants DISABLE ROW LEVEL SECURITY`},
		{"publisher SELECT", `REVOKE SELECT(id,user_id,deleted_at) ON gva_announcements_info FROM r32_announcement_reader`, `GRANT SELECT(id,user_id,deleted_at) ON gva_announcements_info TO r32_announcement_reader`},
		{"reader SELECT", `REVOKE SELECT(id,user_id,announcement_id,deleted_at) ON gva_announcement_reads FROM r32_announcement_reader`, `GRANT SELECT(id,user_id,announcement_id,deleted_at) ON gva_announcement_reads TO r32_announcement_reader`},
		{"account enable SELECT", `REVOKE SELECT(enable) ON sys_users FROM r32_announcement_reader`, `GRANT SELECT(enable) ON sys_users TO r32_announcement_reader`},
	} {
		t.Run(tc.name+" fails without partial JSON", func(t *testing.T) {
			exec(tc.change)
			defer exec(tc.restore)
			output, err := invoke(ctx, readerPath, "--module", "announcement")
			if err == nil || err.Error() != "组织归属命令失败（SQLSTATE 42501）" || len(output) != 0 {
				t.Fatalf("want sanitized denial without partial JSON: %v %q", err, output)
			}
		})
	}
	t.Run("announcement never scans schedule or draft tables", func(t *testing.T) {
		exec(`REVOKE SELECT ON work_schedules,work_schedule_notifications,smart_drafts FROM r32_announcement_reader;
   ALTER TABLE work_schedules ENABLE ROW LEVEL SECURITY; ALTER TABLE work_schedule_notifications ENABLE ROW LEVEL SECURITY; ALTER TABLE smart_drafts ENABLE ROW LEVEL SECURITY`)
		defer exec(`GRANT SELECT ON work_schedules,work_schedule_notifications,smart_drafts TO r32_announcement_reader;
   ALTER TABLE work_schedules DISABLE ROW LEVEL SECURITY; ALTER TABLE work_schedule_notifications DISABLE ROW LEVEL SECURITY; ALTER TABLE smart_drafts DISABLE ROW LEVEL SECURITY`)
		check(t, run(t, readerPath, "--module", "announcement"), ready)
	})
	t.Run("existing modules never scan protected announcements or reads", func(t *testing.T) {
		exec(`REVOKE SELECT(id,user_id,deleted_at) ON gva_announcements_info FROM r32_announcement_reader;
   REVOKE SELECT(id,user_id,announcement_id,deleted_at) ON gva_announcement_reads FROM r32_announcement_reader;
   ALTER TABLE gva_announcements_info ENABLE ROW LEVEL SECURITY; ALTER TABLE gva_announcement_reads ENABLE ROW LEVEL SECURITY`)
		defer exec(`GRANT SELECT(id,user_id,deleted_at) ON gva_announcements_info TO r32_announcement_reader;
   GRANT SELECT(id,user_id,announcement_id,deleted_at) ON gva_announcement_reads TO r32_announcement_reader;
   ALTER TABLE gva_announcements_info DISABLE ROW LEVEL SECURITY; ALTER TABLE gva_announcement_reads DISABLE ROW LEVEL SECURITY`)
		for _, module := range []string{"", "schedule", "smart-draft"} {
			var args []string
			if module != "" {
				args = []string{"--module", module}
			}
			if _, ok := run(t, readerPath, args...)["announcement"]; ok {
				t.Fatalf("%q included announcement report", module)
			}
		}
	})
}
