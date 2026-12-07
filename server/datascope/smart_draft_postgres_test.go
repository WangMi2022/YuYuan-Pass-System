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

func TestSmartDraftPlanPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run datascope/verify-postgres.sh with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	cfg.RuntimeParams["search_path"] = "scope_smart_draft_plan"
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	exec := func(query string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scope_smart_draft_plan;
		CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
		CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
		INSERT INTO sys_users VALUES (1,NULL,1),(2,CURRENT_TIMESTAMP,1),(3,NULL,2),
			(4,NULL,1),(5,NULL,1),(6,NULL,1),(7,NULL,1),(8,NULL,1),(9,NULL,1),(10,NULL,1),(11,NULL,1);
		INSERT INTO sys_authorities VALUES (888,NULL);
		CREATE TABLE smart_drafts (id bigint PRIMARY KEY, user_id bigint, deleted_at timestamptz);
		INSERT INTO smart_drafts VALUES (10,1,NULL),(11,404,NULL),(12,0,CURRENT_TIMESTAMP),
			(13,NULL,NULL),(14,0,NULL),(15,-1,NULL),(16,2,NULL),(17,3,NULL),(18,4,NULL),
			(19,5,NULL),(20,6,NULL),(21,7,NULL),(22,8,NULL),(23,9,NULL),(24,10,NULL),(25,11,NULL)`)
	writeConfig := func(user, searchPath string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		content := fmt.Sprintf("system:\n  db-type: pgsql\npgsql:\n  path: 127.0.0.1\n  port: '5432'\n  db-name: maa_datascope_test\n  username: %s\n  config: sslmode=disable application_name=maa_smart_draft_plan_fixture search_path=%s\n", user, searchPath)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	configPath := writeConfig("maa_fixture", "scope_smart_draft_plan")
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
	checkDraft := func(t *testing.T, report map[string]json.RawMessage, expected string) {
		t.Helper()
		var got, want any
		if err := json.Unmarshal(report["smartDraft"], &got); err != nil {
			t.Fatalf("missing smart draft report: %v", err)
		}
		if err := json.Unmarshal([]byte(expected), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("smart draft report: got %s, want %s", report["smartDraft"], expected)
		}
		if _, ok := report["schedule"]; ok {
			t.Fatal("smart draft plan also scanned schedules")
		}
	}
	legacy := `{"schema":"available","tenantSchema":"unprepared","drafts":{"total":16,"softDeleted":1,"verified":0,"ownerIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":1,"organization_unverified":9}},"backfill":{"state":"blocked","blockers":["organization_not_ready","smart_draft_tenant_schema_not_expanded"]}}`

	t.Run("all legacy owner classes without payload or organization tables", func(t *testing.T) {
		checkDraft(t, run(t, configPath, "--module", "smart-draft"), legacy)
		if _, found := run(t, configPath)["smartDraft"]; found {
			t.Fatal("default organization plan scanned smart drafts")
		}
	})
	for _, tc := range []struct{ name, change, restore string }{
		{"missing draft id", `ALTER TABLE smart_drafts RENAME COLUMN id TO fixture_id`, `ALTER TABLE smart_drafts RENAME COLUMN fixture_id TO id`},
		{"missing draft owner", `ALTER TABLE smart_drafts RENAME COLUMN user_id TO fixture_owner`, `ALTER TABLE smart_drafts RENAME COLUMN fixture_owner TO user_id`},
		{"missing draft deletion", `ALTER TABLE smart_drafts RENAME COLUMN deleted_at TO fixture_deleted`, `ALTER TABLE smart_drafts RENAME COLUMN fixture_deleted TO deleted_at`},
		{"missing draft key", `ALTER TABLE smart_drafts DROP CONSTRAINT smart_drafts_pkey`, `ALTER TABLE smart_drafts ADD PRIMARY KEY (id)`},
		{"missing owner key", `ALTER TABLE sys_users DROP CONSTRAINT sys_users_pkey`, `ALTER TABLE sys_users ADD PRIMARY KEY (id)`},
		{"missing owner enable", `ALTER TABLE sys_users RENAME COLUMN enable TO fixture_enable`, `ALTER TABLE sys_users RENAME COLUMN fixture_enable TO enable`},
		{"ordinary inherited drafts", `CREATE TABLE fixture_draft_child () INHERITS (smart_drafts)`, `DROP TABLE fixture_draft_child`},
		{"ordinary inherited owners", `CREATE TABLE fixture_owner_child () INHERITS (sys_users)`, `DROP TABLE fixture_owner_child`},
		{"draft view", `ALTER TABLE smart_drafts RENAME TO fixture_drafts; CREATE VIEW smart_drafts AS SELECT * FROM fixture_drafts`, `DROP VIEW smart_drafts; ALTER TABLE fixture_drafts RENAME TO smart_drafts`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(tc.change)
			defer exec(tc.restore)
			checkDraft(t, run(t, configPath, "--module", "smart-draft"), `{"schema":"partial"}`)
		})
	}
	t.Run("absent module cannot borrow a later search path entry", func(t *testing.T) {
		exec(`CREATE SCHEMA scope_smart_draft_shadow; CREATE TABLE scope_smart_draft_shadow.smart_drafts (LIKE smart_drafts INCLUDING ALL); ALTER TABLE smart_drafts RENAME TO fixture_drafts`)
		defer exec(`ALTER TABLE fixture_drafts RENAME TO smart_drafts`)
		path := writeConfig("maa_fixture", "scope_smart_draft_plan,scope_smart_draft_shadow")
		checkDraft(t, run(t, path, "--module", "smart-draft"), `{"schema":"absent"}`)
	})
	t.Run("empty available table has explicit zero counts", func(t *testing.T) {
		exec(`ALTER TABLE smart_drafts RENAME TO fixture_drafts; CREATE TABLE smart_drafts (LIKE fixture_drafts INCLUDING ALL)`)
		defer exec(`DROP TABLE smart_drafts; ALTER TABLE fixture_drafts RENAME TO smart_drafts`)
		checkDraft(t, run(t, configPath, "--module", "smart-draft"), `{"schema":"available","tenantSchema":"unprepared","drafts":{"total":0,"softDeleted":0,"verified":0,"ownerIssues":{}},"backfill":{"state":"blocked","blockers":["organization_not_ready","smart_draft_tenant_schema_not_expanded"]}}`)
	})
	t.Run("concurrent commit stays outside the established read snapshot", func(t *testing.T) {
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var blocker int
		if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blocker); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `LOCK TABLE smart_drafts IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		callCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		type outcome struct {
			output []byte
			err    error
		}
		done := make(chan outcome, 1)
		go func() {
			output, err := invoke(callCtx, configPath, "--module", "smart-draft")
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
			if err := observer.QueryRowContext(barrierCtx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name = 'maa_smart_draft_plan_fixture' AND $1 = ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			if blocked {
				break
			}
			select {
			case result := <-done:
				consumed = true
				t.Fatalf("plan finished before the exact lock barrier: %v", result.err)
			case <-barrierCtx.Done():
				t.Fatal("plan did not reach the exact lock barrier")
			case <-ticker.C:
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO smart_drafts VALUES (999,1,NULL)`); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		result := <-done
		consumed = true
		if result.err != nil {
			t.Fatal(result.err)
		}
		var report map[string]json.RawMessage
		if err := json.Unmarshal(result.output, &report); err != nil {
			t.Fatal(err)
		}
		checkDraft(t, report, legacy)
		checkDraft(t, run(t, configPath, "--module", "smart-draft"), strings.Replace(strings.Replace(legacy, `"total":16`, `"total":17`, 1), `"organization_unverified":9`, `"organization_unverified":10`, 1))
		exec(`DELETE FROM smart_drafts WHERE id = 999`)
	})

	exec(`ALTER TABLE sys_users ADD COLUMN tenant_id bigint, ADD COLUMN primary_department_id bigint;
		ALTER TABLE sys_authorities ADD COLUMN data_scope text;
		UPDATE sys_authorities SET data_scope = 'all';
		CREATE TABLE sys_tenants (id bigint PRIMARY KEY, code text, status text, is_default boolean);
		CREATE TABLE sys_departments (id bigint PRIMARY KEY, tenant_id bigint, code text, status text, parent_id bigint, path text);
		CREATE TABLE sys_user_departments (tenant_id bigint, user_id bigint, department_id bigint, is_primary boolean);
		INSERT INTO sys_tenants VALUES (100,'default','active',true),(200,'peer','active',false),(300,'disabled','disabled',false);
		INSERT INTO sys_departments VALUES (1000,100,'root','active',NULL,'/'),(1001,100,'child','disabled',1000,'/1000/'),(2000,200,'root','active',NULL,'/'),(3000,300,'root','active',NULL,'/');
		UPDATE sys_users SET tenant_id = 100, primary_department_id = 1000 WHERE id IN (1,5,6,11);
		UPDATE sys_users SET tenant_id = 100, primary_department_id = 1001 WHERE id = 7;
		UPDATE sys_users SET tenant_id = 100, primary_department_id = 2000 WHERE id = 8;
		UPDATE sys_users SET tenant_id = 200, primary_department_id = 2000 WHERE id = 9;
		UPDATE sys_users SET tenant_id = 300, primary_department_id = 3000 WHERE id = 10;
		INSERT INTO sys_user_departments VALUES (100,1,1000,true),(100,6,1001,true),(100,7,1001,true),(100,8,2000,true),(200,9,2000,true),(300,10,3000,true),(100,11,1000,true),(100,11,1000,true)`)
	ready := `{"schema":"available","tenantSchema":"unprepared","drafts":{"total":16,"softDeleted":1,"verified":2,"ownerIssues":{"invalid_user_id":3,"missing_user":1,"deleted_user":1,"inactive_user":1,"unassigned_organization":1,"missing_primary_membership":1,"conflicting_organization":3,"inactive_organization":2}},"backfill":{"state":"blocked","blockers":["smart_draft_tenant_schema_not_expanded"]}}`
	t.Run("current organization classifications do not establish history", func(t *testing.T) {
		checkDraft(t, run(t, configPath, "--module", "smart-draft"), ready)
		exec(`ALTER TABLE smart_drafts ADD COLUMN tenant_id bigint; UPDATE smart_drafts SET tenant_id = -7654321`)
		checkDraft(t, run(t, configPath, "--module", "smart-draft"), strings.Replace(ready, `"tenantSchema":"unprepared"`, `"tenantSchema":"partial"`, 1))
	})
	ready = strings.Replace(ready, `"tenantSchema":"unprepared"`, `"tenantSchema":"partial"`, 1)
	legacy = strings.Replace(legacy, `"tenantSchema":"unprepared"`, `"tenantSchema":"partial"`, 1)
	for _, tc := range []struct{ name, change, restore string }{
		{"partial organization column", `ALTER TABLE sys_user_departments RENAME COLUMN is_primary TO fixture_primary`, `ALTER TABLE sys_user_departments RENAME COLUMN fixture_primary TO is_primary`},
		{"partial organization key", `ALTER TABLE sys_departments DROP CONSTRAINT sys_departments_pkey`, `ALTER TABLE sys_departments ADD PRIMARY KEY (id)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(tc.change)
			defer exec(tc.restore)
			report := run(t, configPath, "--module", "smart-draft")
			checkDraft(t, report, legacy)
			if string(report["schema"]) != `"partial"` {
				t.Fatal("partial organization presented as ready")
			}
		})
	}

	exec(`ALTER TABLE smart_drafts ADD COLUMN payload text DEFAULT 'fixture-private-payload', ADD COLUMN source_id bigint DEFAULT 7654321, ADD COLUMN last_error text DEFAULT 'fixture-private-error';
		CREATE ROLE maa_smart_draft_reader LOGIN;
		GRANT USAGE ON SCHEMA scope_smart_draft_plan TO maa_smart_draft_reader;
		GRANT SELECT ON ALL TABLES IN SCHEMA scope_smart_draft_plan TO maa_smart_draft_reader;
		REVOKE SELECT ON smart_drafts FROM maa_smart_draft_reader;
		GRANT SELECT (id,user_id,deleted_at) ON smart_drafts TO maa_smart_draft_reader;
		ALTER ROLE maa_smart_draft_reader SET default_transaction_read_only = on`)
	readerPath := writeConfig("maa_smart_draft_reader", "scope_smart_draft_plan")
	t.Run("real select only role needs no private columns and leaves records intact", func(t *testing.T) {
		fingerprint := func() string {
			t.Helper()
			var result string
			if err := pool.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(d) ORDER BY id)::text FROM smart_drafts d`).Scan(&result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		before := fingerprint()
		checkDraft(t, run(t, readerPath, "--module", "smart-draft"), ready)
		if fingerprint() != before {
			t.Fatal("read-only plan changed draft records")
		}
	})
	for _, tc := range []struct{ name, change, restore string }{
		{"draft RLS", `ALTER TABLE smart_drafts ENABLE ROW LEVEL SECURITY`, `ALTER TABLE smart_drafts DISABLE ROW LEVEL SECURITY`},
		{"owner RLS", `ALTER TABLE sys_users ENABLE ROW LEVEL SECURITY`, `ALTER TABLE sys_users DISABLE ROW LEVEL SECURITY`},
		{"organization RLS", `ALTER TABLE sys_tenants ENABLE ROW LEVEL SECURITY`, `ALTER TABLE sys_tenants DISABLE ROW LEVEL SECURITY`},
		{"draft SELECT denied", `REVOKE SELECT (id,user_id,deleted_at) ON smart_drafts FROM maa_smart_draft_reader`, `GRANT SELECT (id,user_id,deleted_at) ON smart_drafts TO maa_smart_draft_reader`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(tc.change)
			defer exec(tc.restore)
			output, err := invoke(ctx, readerPath, "--module", "smart-draft")
			if err == nil || !strings.Contains(err.Error(), "SQLSTATE 42501") || len(output) != 0 {
				t.Fatalf("want sanitized denial and no partial report: %q, %v", output, err)
			}
			if tc.name == "draft SELECT denied" {
				if _, found := run(t, readerPath)["smartDraft"]; found {
					t.Fatal("default plan accessed protected drafts")
				}
			}
		})
	}
}
