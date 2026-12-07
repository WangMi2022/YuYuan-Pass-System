package datascope

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func TestSmartDraftBackfillPlanPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run datascope/verify-postgres.sh with disposable PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	const schema = "scope_draft_backfill_plan"
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	exec := func(statement string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig := func(user string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		content := fmt.Sprintf("system:\n  db-type: pgsql\npgsql:\n  path: 127.0.0.1\n  port: '5432'\n  db-name: maa_datascope_test\n  username: %s\n  config: sslmode=disable application_name=maa_draft_backfill_plan_fixture search_path=%s\n", user, schema)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := writeConfig("maa_fixture")
	invoke := func(callCtx context.Context, path string, args ...string) ([]byte, error) {
		var output bytes.Buffer
		err := Run(callCtx, append([]string{"--config", path, "--module", "smart-draft"}, args...), &output)
		return output.Bytes(), err
	}
	plan := func(t *testing.T, path string, args ...string) map[string]json.RawMessage {
		t.Helper()
		output, err := invoke(ctx, path, args...)
		if err != nil {
			t.Fatalf("plan: %q, %v", output, err)
		}
		var report struct {
			SmartDraft map[string]json.RawMessage `json:"smartDraft"`
		}
		if err := json.Unmarshal(output, &report); err != nil || report.SmartDraft == nil {
			t.Fatalf("invalid smart draft plan: %q, %v", output, err)
		}
		return report.SmartDraft
	}
	check := func(t *testing.T, report map[string]json.RawMessage, field, expected string) {
		t.Helper()
		var got, want any
		if err := json.Unmarshal(report[field], &got); err != nil {
			t.Fatalf("missing %s: %s, %v", field, report[field], err)
		}
		if err := json.Unmarshal([]byte(expected), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %s, want %s", field, report[field], expected)
		}
	}
	exec(`CREATE SCHEMA scope_draft_backfill_plan;
		CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
		CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
		CREATE TABLE smart_drafts (id bigint PRIMARY KEY, user_id bigint NOT NULL, deleted_at timestamptz);
		INSERT INTO sys_users VALUES (1,NULL,1);
		INSERT INTO sys_authorities VALUES (888,NULL);
		INSERT INTO smart_drafts VALUES (10,1,NULL),(11,1,CURRENT_TIMESTAMP),(12,1,NULL)`)
	for _, args := range [][]string{
		{"bootstrap", "--expect-db", cfg.Database, "--confirm-bootstrap"},
		{"expand-smart-draft", "--expect-db", cfg.Database, "--expect-schema", schema, "--confirm-smart-draft-expand"},
	} {
		var output bytes.Buffer
		if err := Run(ctx, append(args, "--config", path), &output); err != nil {
			t.Fatalf("fixture preparation: %q, %v", output.String(), err)
		}
	}
	exec(`UPDATE smart_drafts SET tenant_id=1 WHERE id=12`)
	t.Run("current valid owners cannot substitute for history", func(t *testing.T) {
		report := plan(t, path)
		check(t, report, "drafts", `{"total":3,"softDeleted":1,"verified":2,"ownerIssues":{}}`)
		check(t, report, "backfill", `{"state":"available","blockers":[],"drafts":{"candidates":0,"alreadyAssigned":1,"blocked":{"historical_evidence_missing":1}}}`)
	})
	t.Run("only independently evidenced drafts become candidates", func(t *testing.T) {
		evidence := filepath.Join(t.TempDir(), "private-history.csv")
		if err := os.WriteFile(evidence, []byte("database,schema,draft_id,user_id,tenant_id\nmaa_datascope_test,scope_draft_backfill_plan,10,1,1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		report := plan(t, path, "--smart-draft-evidence", evidence)
		check(t, report, "backfill", `{"state":"available","blockers":[],"drafts":{"candidates":1,"alreadyAssigned":1,"blocked":{}}}`)
		check(t, plan(t, path), "backfill", `{"state":"available","blockers":[],"drafts":{"candidates":0,"alreadyAssigned":1,"blocked":{"historical_evidence_missing":1}}}`)
	})

	exec(`INSERT INTO sys_tenants (id,code,name) VALUES (2,'peer','peer');
		INSERT INTO sys_departments (id,tenant_id,parent_id,code,name,path,status) VALUES
			(2,2,NULL,'root','peer root','/','active'),(3,1,1,'disabled','disabled','/1/','disabled');
		INSERT INTO sys_users (id,deleted_at,enable,tenant_id,primary_department_id) VALUES
			(2,NULL,2,1,1),(3,CURRENT_TIMESTAMP,1,1,1),(4,NULL,2,1,1),
			(5,NULL,1,NULL,NULL),(6,NULL,1,1,1),(7,NULL,1,1,1),(8,NULL,1,1,3),(9,NULL,1,2,2);
		INSERT INTO sys_user_departments (tenant_id,user_id,department_id,is_primary) VALUES
			(1,2,1,true),(1,3,1,true),(1,4,1,true),(1,7,1,true),(1,8,3,true),(2,9,2,true);
		SET session_replication_role=replica;
		UPDATE sys_users SET primary_department_id=777 WHERE id=7;
		INSERT INTO smart_drafts (id,user_id,tenant_id) VALUES
			(13,1,NULL),(14,1,NULL),(15,1,NULL),(16,2,999),(17,404,NULL),(18,0,NULL),
			(19,3,NULL),(20,4,NULL),(21,5,NULL),(22,6,NULL),(23,7,NULL),(24,8,NULL),
			(25,1,999),(26,9,NULL),(27,9,NULL),(28,1,NULL);
		SET session_replication_role=origin;
		ALTER TABLE smart_drafts ADD COLUMN payload text DEFAULT 'private-fixture-payload',
			ADD COLUMN source_id bigint DEFAULT 10, ADD COLUMN last_error text DEFAULT 'private-fixture-error',
			ADD COLUMN status text DEFAULT 'confirmed', ADD COLUMN expires_at timestamptz DEFAULT '2000-01-01'`)
	writeEvidence := func(database, schema string, rows ...string) string {
		t.Helper()
		var content strings.Builder
		content.WriteString("database,schema,draft_id,user_id,tenant_id\n")
		for _, row := range rows {
			fmt.Fprintf(&content, "%s,%s,%s\n", database, schema, row)
		}
		path := filepath.Join(t.TempDir(), "private-fixture-history.csv")
		if err := os.WriteFile(path, []byte(content.String()), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	evidence := writeEvidence(cfg.Database, schema, "10,1,1", "11,1,1", "12,9,2", "14,2,1", "15,1,2", "16,2,1", "17,1,1", "18,1,1", "19,3,1", "20,4,1", "21,5,1", "22,6,1", "23,7,1", "24,8,1", "25,1,1", "26,9,2", "30,1,1", "9997,1,1")
	const backfill = `{"state":"available","blockers":[],"drafts":{"candidates":2,"alreadyAssigned":1,"blocked":{"historical_evidence_missing":3,"historical_evidence_mismatch":2,"inactive_user":2,"missing_user":1,"invalid_user_id":1,"deleted_user":1,"unassigned_organization":1,"missing_primary_membership":1,"conflicting_organization":1,"inactive_organization":1,"tenant_mismatch":1}}}`
	t.Run("owner and stored tenant checks precede evidence without source inference", func(t *testing.T) {
		report := plan(t, path, "--smart-draft-evidence", evidence)
		check(t, report, "backfill", backfill)
		check(t, report, "drafts", `{"total":19,"softDeleted":1,"verified":9,"ownerIssues":{"inactive_user":2,"missing_user":1,"invalid_user_id":1,"deleted_user":1,"unassigned_organization":1,"missing_primary_membership":1,"conflicting_organization":1,"inactive_organization":1}}`)
	})
	for _, target := range []struct{ database, schema string }{
		{"private-fixture-database", schema}, {cfg.Database, "private-fixture-schema"},
	} {
		t.Run("evidence target mismatch "+target.database+" "+target.schema, func(t *testing.T) {
			output, err := invoke(ctx, path, "--smart-draft-evidence", writeEvidence(target.database, target.schema, "10,1,1"))
			if !errors.Is(err, ErrSmartDraftEvidenceTarget) || len(output) != 0 || strings.Contains(err.Error(), "private-fixture") {
				t.Fatalf("target mismatch must fail without partial JSON or evidence: %q, %v", output, err)
			}
		})
	}

	exec(`CREATE ROLE maa_draft_backfill_reader LOGIN;
		GRANT USAGE ON SCHEMA scope_draft_backfill_plan TO maa_draft_backfill_reader;
		GRANT SELECT ON ALL TABLES IN SCHEMA scope_draft_backfill_plan TO maa_draft_backfill_reader;
		REVOKE SELECT ON smart_drafts FROM maa_draft_backfill_reader;
		GRANT SELECT (id,user_id,deleted_at,tenant_id) ON smart_drafts TO maa_draft_backfill_reader;
		ALTER ROLE maa_draft_backfill_reader SET default_transaction_read_only=on`)
	readerPath := writeConfig("maa_draft_backfill_reader")
	t.Run("SELECT only role needs no payload source status or expiry and leaves rows intact", func(t *testing.T) {
		fingerprint := func() string {
			t.Helper()
			var result string
			if err := pool.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(d) ORDER BY id)::text FROM smart_drafts d`).Scan(&result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		before := fingerprint()
		report := plan(t, readerPath, "--smart-draft-evidence", evidence)
		check(t, report, "backfill", backfill)
		if fingerprint() != before {
			t.Fatal("read-only rehearsal changed draft records")
		}
		encoded, _ := json.Marshal(report)
		if strings.Contains(string(encoded), "private-fixture") || strings.Contains(string(encoded), "scope_draft_backfill_plan") {
			t.Fatalf("private fields or evidence leaked: %s", encoded)
		}
	})
	for _, tc := range []struct{ name, change, restore string }{
		{"draft RLS", `ALTER TABLE smart_drafts ENABLE ROW LEVEL SECURITY`, `ALTER TABLE smart_drafts DISABLE ROW LEVEL SECURITY`},
		{"owner RLS", `ALTER TABLE sys_users ENABLE ROW LEVEL SECURITY`, `ALTER TABLE sys_users DISABLE ROW LEVEL SECURITY`},
		{"membership RLS", `ALTER TABLE sys_user_departments ENABLE ROW LEVEL SECURITY`, `ALTER TABLE sys_user_departments DISABLE ROW LEVEL SECURITY`},
		{"tenant SELECT denied", `REVOKE SELECT (tenant_id) ON smart_drafts FROM maa_draft_backfill_reader`, `GRANT SELECT (tenant_id) ON smart_drafts TO maa_draft_backfill_reader`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(tc.change)
			defer exec(tc.restore)
			output, err := invoke(ctx, readerPath, "--smart-draft-evidence", evidence)
			if err == nil || !strings.Contains(err.Error(), "SQLSTATE 42501") || len(output) != 0 || strings.Contains(err.Error(), "private-fixture") {
				t.Fatalf("want sanitized denial with no partial report: %q, %v", output, err)
			}
		})
	}
	for _, tc := range []struct{ name, change, restore, blocked string }{
		{"partial organization", `ALTER TABLE sys_user_departments RENAME COLUMN is_primary TO fixture_primary`, `ALTER TABLE sys_user_departments RENAME COLUMN fixture_primary TO is_primary`, `{"state":"blocked","blockers":["organization_not_ready"]}`},
		{"partial tenant expansion", `ALTER TABLE smart_drafts RENAME COLUMN tenant_id TO fixture_tenant`, `ALTER TABLE smart_drafts RENAME COLUMN fixture_tenant TO tenant_id`, `{"state":"blocked","blockers":["smart_draft_tenant_schema_not_expanded"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(tc.change)
			defer exec(tc.restore)
			check(t, plan(t, readerPath, "--smart-draft-evidence", evidence), "backfill", tc.blocked)
		})
	}

	t.Run("evidence and records share the established read only snapshot", func(t *testing.T) {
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
			output, err := invoke(callCtx, readerPath, "--smart-draft-evidence", evidence)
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
			if err := observer.QueryRowContext(barrierCtx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name='maa_draft_backfill_plan_fixture' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO smart_drafts(id,user_id) VALUES (30,1)`); err != nil {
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
		var report struct {
			SmartDraft map[string]json.RawMessage `json:"smartDraft"`
		}
		if err := json.Unmarshal(result.output, &report); err != nil {
			t.Fatal(err)
		}
		check(t, report.SmartDraft, "backfill", backfill)
		check(t, plan(t, readerPath, "--smart-draft-evidence", evidence), "backfill", strings.Replace(backfill, `"candidates":2`, `"candidates":3`, 1))
		exec(`DELETE FROM smart_drafts WHERE id=30`)
	})
	t.Run("empty expanded table has explicit zero rehearsal counts", func(t *testing.T) {
		exec(`TRUNCATE smart_drafts`)
		check(t, plan(t, readerPath, "--smart-draft-evidence", evidence), "backfill", `{"state":"available","blockers":[],"drafts":{"candidates":0,"alreadyAssigned":0,"blocked":{}}}`)
		exec(`REVOKE SELECT (tenant_id) ON smart_drafts FROM maa_draft_backfill_reader`)
		defer exec(`GRANT SELECT (tenant_id) ON smart_drafts TO maa_draft_backfill_reader`)
		output, err := invoke(ctx, readerPath)
		if err == nil || !strings.Contains(err.Error(), "SQLSTATE 42501") || len(output) != 0 {
			t.Fatalf("empty table must still require tenant SELECT: %q, %v", output, err)
		}
	})
}
