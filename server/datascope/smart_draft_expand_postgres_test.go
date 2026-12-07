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

func TestSmartDraftExpansionPostgres(t *testing.T) {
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
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	exec := func(t *testing.T, statement string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	config := func(t *testing.T, schema, user, options string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		content := fmt.Sprintf("system:\n  db-type: pgsql\npgsql:\n  path: 127.0.0.1\n  port: '5432'\n  db-name: maa_datascope_test\n  username: %s\n  config: sslmode=disable application_name=maa_draft_expand_fixture search_path=%s %s\n", user, schema, options)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	invoke := func(callCtx context.Context, path, mode string, args ...string) ([]byte, error) {
		var output bytes.Buffer
		err := Run(callCtx, append([]string{mode, "--config", path}, args...), &output)
		return output.Bytes(), err
	}
	fixture := func(t *testing.T, schema string, organization bool) string {
		t.Helper()
		quoted := pgx.Identifier{schema}.Sanitize()
		exec(t, `CREATE SCHEMA `+quoted+`; SET search_path = `+quoted+`;
			CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
			CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
			CREATE TABLE smart_drafts (id bigint PRIMARY KEY, user_id bigint NOT NULL, deleted_at timestamptz, dedup_key text UNIQUE, payload text);
			INSERT INTO sys_users VALUES (1,NULL,1),(2,NULL,1);
			INSERT INTO sys_authorities VALUES (888,NULL);
			INSERT INTO smart_drafts VALUES (10,1,NULL,'legacy-key','legacy payload'),(11,404,NULL,NULL,'orphan payload'),(12,2,CURRENT_TIMESTAMP,'deleted-key','deleted payload')`)
		path := config(t, schema, "maa_fixture", "")
		if organization {
			if output, err := invoke(ctx, path, "bootstrap", "--expect-db", cfg.Database, "--confirm-bootstrap"); err != nil {
				t.Fatalf("fixture bootstrap: %q, %v", output, err)
			}
		}
		return path
	}
	expand := func(callCtx context.Context, path, schema string) ([]byte, error) {
		return invoke(callCtx, path, "expand-smart-draft", "--expect-db", cfg.Database, "--expect-schema", schema, "--confirm-smart-draft-expand")
	}
	state := func(t *testing.T, path string) string {
		t.Helper()
		output, err := invoke(ctx, path, "plan", "--module", "smart-draft")
		if err != nil {
			t.Fatalf("plan: %q, %v", output, err)
		}
		var report struct {
			SmartDraft SmartDraftReport `json:"smartDraft"`
		}
		if err := json.Unmarshal(output, &report); err != nil {
			t.Fatal(err)
		}
		if report.SmartDraft.Schema != "available" {
			return report.SmartDraft.Schema
		}
		return report.SmartDraft.TenantSchema
	}
	applied := func(t *testing.T, output []byte, err error, schema string, want bool) {
		t.Helper()
		var result SmartDraftExpansionResult
		if err != nil || json.Unmarshal(output, &result) != nil || result.SchemaName != schema || result.TenantSchema != "expanded" || result.Applied != want {
			t.Fatalf("expansion result: %q, %v; want schema=%s applied=%t", output, err, schema, want)
		}
	}
	denied := func(t *testing.T, output []byte, err error, reason string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), reason) || len(output) != 0 {
			t.Fatalf("want %s without partial report: %q, %v", reason, output, err)
		}
	}

	t.Run("atomic expansion preserves history legacy NULL writes and retry keys", func(t *testing.T) {
		const schema = "scope_draft_expand_main"
		path := fixture(t, schema, true)
		if got := state(t, path); got != "unprepared" {
			t.Fatalf("initial state %s", got)
		}
		fingerprint := func() string {
			t.Helper()
			var result string
			if err := pool.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(d)-'tenant_id' ORDER BY id)::text FROM smart_drafts d`).Scan(&result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		before := fingerprint()
		output, err := expand(ctx, path, schema)
		applied(t, output, err, schema, true)
		if got := state(t, path); got != "expanded" {
			t.Fatalf("state after expansion %s", got)
		}
		if fingerprint() != before {
			t.Fatal("expansion changed historical records")
		}
		var assigned int
		if err := pool.QueryRowContext(ctx, `SELECT count(tenant_id) FROM smart_drafts`).Scan(&assigned); err != nil || assigned != 0 {
			t.Fatalf("history was assigned: %d, %v", assigned, err)
		}
		exec(t, `INSERT INTO smart_drafts (id,user_id,payload) VALUES (13,1,'new legacy payload');
			CREATE INDEX fixture_extra_tenant_query ON smart_drafts (tenant_id,user_id);
			CREATE INDEX fixture_extra_payload_expression ON smart_drafts ((length(payload)))`)
		for _, key := range []string{"legacy-key", "deleted-key"} {
			result, err := pool.ExecContext(ctx, `INSERT INTO smart_drafts (id,user_id,dedup_key,payload) VALUES (14,1,$1,'retry') ON CONFLICT(dedup_key) DO NOTHING`, key)
			if err != nil {
				t.Fatal(err)
			}
			if count, err := result.RowsAffected(); err != nil || count != 0 {
				t.Fatalf("retry changed existing history: %d, %v", count, err)
			}
		}
		output, err = expand(ctx, path, schema)
		applied(t, output, err, schema, false)
		if err := pool.QueryRowContext(ctx, `SELECT count(tenant_id) FROM smart_drafts`).Scan(&assigned); err != nil || assigned != 0 {
			t.Fatalf("legacy writer received tenant: %d, %v", assigned, err)
		}
		exec(t, `INSERT INTO sys_tenants (code,name) VALUES ('peer','peer');
			INSERT INTO sys_departments (tenant_id,code,name,path) SELECT id,'root','root','/' FROM sys_tenants WHERE code='peer';
			INSERT INTO sys_users (id,enable,tenant_id,primary_department_id) SELECT 3,1,tenant_id,id FROM sys_departments WHERE tenant_id=(SELECT id FROM sys_tenants WHERE code='peer')`)
		rejectFK := func(statement, code string) {
			t.Helper()
			_, err := pool.ExecContext(ctx, statement)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != code || pgErr.ConstraintName != "fk_smart_drafts_tenant_user" {
				t.Fatalf("expected exact tenant/user FK with SQLSTATE %s: %v", code, err)
			}
		}
		rejectFK(`UPDATE smart_drafts SET tenant_id=(SELECT id FROM sys_tenants WHERE code='peer') WHERE id=10`, "23503")
		exec(t, `UPDATE smart_drafts SET tenant_id=(SELECT tenant_id FROM sys_users WHERE id=1) WHERE id=10`)
		rejectFK(`UPDATE smart_drafts SET user_id=3 WHERE id=10`, "23503")
		rejectFK(`DELETE FROM sys_users WHERE id=1`, "23001")
	})

	t.Run("database schema and session guards leave the target untouched", func(t *testing.T) {
		const schema = "scope_draft_expand_target"
		path := fixture(t, schema, true)
		for _, target := range []struct {
			database, schema string
			expected         error
		}{
			{"fixture-private-database", schema, ErrDatabaseMismatch},
			{cfg.Database, "fixture-private-schema", ErrSchemaMismatch},
		} {
			output, err := invoke(ctx, path, "expand-smart-draft", "--expect-db", target.database, "--expect-schema", target.schema, "--confirm-smart-draft-expand")
			if !errors.Is(err, target.expected) || len(output) != 0 || strings.Contains(err.Error(), "fixture-private") {
				t.Fatalf("target guard leaked or ran: %q, %v", output, err)
			}
		}
		replica := config(t, schema, "maa_fixture", "options='-c session_replication_role=replica'")
		output, err := expand(ctx, replica, schema)
		denied(t, output, err, "smart_draft_requires_origin_session")
		cancelled, stop := context.WithCancel(ctx)
		stop()
		output, err = expand(cancelled, path, schema)
		denied(t, output, err, "超时或已取消")
		if got := state(t, path); got != "unprepared" {
			t.Fatalf("guard changed state: %s", got)
		}
	})
	for index, tc := range []struct {
		name, change, reason, state string
		organization                bool
	}{
		{"organization absent", "", "organization_structure_required", "unprepared", false},
		{"nullable user", `ALTER TABLE smart_drafts ALTER COLUMN user_id DROP NOT NULL`, "unsafe_smart_draft_legacy_keys_or_hooks", "unprepared", true},
		{"small draft id", `ALTER TABLE smart_drafts ALTER COLUMN id TYPE integer`, "unsafe_smart_draft_legacy_keys_or_hooks", "unprepared", true},
		{"missing draft key", `ALTER TABLE smart_drafts DROP CONSTRAINT smart_drafts_pkey`, "incomplete_smart_draft_schema", "partial", true},
		{"ordinary inheritance", `CREATE TABLE fixture_inherited_drafts () INHERITS (smart_drafts)`, "incomplete_smart_draft_schema", "partial", true},
		{"partial tenant column", `ALTER TABLE smart_drafts ADD COLUMN tenant_id bigint`, "partial_smart_draft_expansion", "partial", true},
		{"reserved index collision", `CREATE TABLE fixture_index_owner (id bigint); CREATE INDEX idx_smart_drafts_tenant_user_id ON fixture_index_owner (id)`, "partial_smart_draft_expansion", "partial", true},
		{"unknown write hook", `CREATE FUNCTION fixture_hook() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$; CREATE TRIGGER fixture_hook BEFORE INSERT ON smart_drafts FOR EACH ROW EXECUTE FUNCTION fixture_hook()`, "unsafe_smart_draft_legacy_keys_or_hooks", "unprepared", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := fmt.Sprintf("scope_draft_expand_unsafe_%d", index)
			path := fixture(t, schema, tc.organization)
			if tc.change != "" {
				exec(t, tc.change)
			}
			output, err := expand(ctx, path, schema)
			denied(t, output, err, tc.reason)
			if got := state(t, path); got != tc.state {
				t.Fatalf("unsafe target changed state: %s, want %s", got, tc.state)
			}
		})
	}
	for index, tc := range []struct{ name, change string }{
		{"tenant default", `ALTER TABLE smart_drafts ALTER COLUMN tenant_id SET DEFAULT 0`},
		{"tenant check", `ALTER TABLE smart_drafts ADD CONSTRAINT fixture_null_rejection CHECK (tenant_id IS NOT NULL) NOT VALID`},
		{"tenant nonnullable", `TRUNCATE smart_drafts; ALTER TABLE smart_drafts ALTER COLUMN tenant_id SET NOT NULL`},
		{"missing index", `DROP INDEX idx_smart_drafts_tenant_user_id`},
		{"index column order", `DROP INDEX idx_smart_drafts_tenant_user_id; CREATE INDEX idx_smart_drafts_tenant_user_id ON smart_drafts (user_id,tenant_id,id)`},
		{"partial index", `DROP INDEX idx_smart_drafts_tenant_user_id; CREATE INDEX idx_smart_drafts_tenant_user_id ON smart_drafts (tenant_id,user_id,id) WHERE tenant_id IS NOT NULL`},
		{"include index", `DROP INDEX idx_smart_drafts_tenant_user_id; CREATE INDEX idx_smart_drafts_tenant_user_id ON smart_drafts (tenant_id,user_id) INCLUDE (id)`},
		{"descending index", `DROP INDEX idx_smart_drafts_tenant_user_id; CREATE INDEX idx_smart_drafts_tenant_user_id ON smart_drafts (tenant_id,user_id,id DESC)`},
		{"deferrable fk", `ALTER TABLE smart_drafts ALTER CONSTRAINT fk_smart_drafts_tenant_user DEFERRABLE`},
		{"unvalidated fk", `ALTER TABLE smart_drafts DROP CONSTRAINT fk_smart_drafts_tenant_user; ALTER TABLE smart_drafts ADD CONSTRAINT fk_smart_drafts_tenant_user FOREIGN KEY (tenant_id,user_id) REFERENCES sys_users(tenant_id,id) ON DELETE RESTRICT NOT VALID`},
		{"cascade fk", `ALTER TABLE smart_drafts DROP CONSTRAINT fk_smart_drafts_tenant_user; ALTER TABLE smart_drafts ADD CONSTRAINT fk_smart_drafts_tenant_user FOREIGN KEY (tenant_id,user_id) REFERENCES sys_users(tenant_id,id) ON DELETE CASCADE`},
		{"disabled ri trigger", `ALTER TABLE smart_drafts DISABLE TRIGGER ALL`},
		{"additional match full fk", `ALTER TABLE smart_drafts ADD CONSTRAINT fixture_extra_full FOREIGN KEY (tenant_id,user_id) REFERENCES sys_users(tenant_id,id) MATCH FULL ON DELETE RESTRICT NOT VALID`},
		{"additional nulls not distinct unique", `CREATE UNIQUE INDEX fixture_extra_null_ownership ON smart_drafts (tenant_id,user_id) NULLS NOT DISTINCT`},
		{"additional tenant expression index", `CREATE INDEX fixture_extra_tenant_expression ON smart_drafts ((coalesce(tenant_id,0)))`},
		{"additional tenant predicate index", `CREATE INDEX fixture_extra_tenant_predicate ON smart_drafts (id) WHERE tenant_id IS NULL`},
		{"additional whole row expression index", `CREATE FUNCTION fixture_extra_row(smart_drafts) RETURNS bigint LANGUAGE sql IMMUTABLE AS $$ SELECT ($1).user_id $$; CREATE INDEX fixture_extra_whole_row ON smart_drafts (fixture_extra_row(smart_drafts))`},
		{"additional pinned whole row mixed index", `CREATE INDEX fixture_extra_pinned_mixed ON smart_drafts (payload, pg_catalog.hash_record(smart_drafts))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := fmt.Sprintf("scope_draft_expand_drift_%d", index)
			path := fixture(t, schema, true)
			output, err := expand(ctx, path, schema)
			applied(t, output, err, schema, true)
			exec(t, tc.change)
			if got := state(t, path); got != "partial" {
				t.Fatalf("drift presented as %s", got)
			}
			output, err = expand(ctx, path, schema)
			denied(t, output, err, "partial_smart_draft_expansion")
		})
	}
	t.Run("a late DDL failure rolls back both the column and FK", func(t *testing.T) {
		const schema = "scope_draft_expand_rollback"
		path := fixture(t, schema, true)
		exec(t, `CREATE FUNCTION fixture_reject_index() RETURNS event_trigger LANGUAGE plpgsql AS $$ BEGIN
			IF current_schema() = 'scope_draft_expand_rollback' THEN RAISE EXCEPTION 'fixture-private-ddl-rejection' USING ERRCODE='23514'; END IF; END $$;
			CREATE EVENT TRIGGER fixture_draft_index_rejection ON ddl_command_end WHEN TAG IN ('CREATE INDEX') EXECUTE FUNCTION fixture_reject_index()`)
		defer exec(t, `DROP EVENT TRIGGER fixture_draft_index_rejection`)
		output, err := expand(ctx, path, schema)
		denied(t, output, err, "SQLSTATE 23514")
		if strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("raw DDL rejection escaped")
		}
		if got := state(t, path); got != "unprepared" {
			t.Fatalf("DDL artifacts survived rollback: %s", got)
		}
	})
	t.Run("a select only role cannot expand schema", func(t *testing.T) {
		const schema = "scope_draft_expand_reader"
		path := fixture(t, schema, true)
		exec(t, `CREATE ROLE maa_draft_expansion_reader LOGIN;
			GRANT USAGE ON SCHEMA scope_draft_expand_reader TO maa_draft_expansion_reader;
			GRANT SELECT ON ALL TABLES IN SCHEMA scope_draft_expand_reader TO maa_draft_expansion_reader`)
		reader := config(t, schema, "maa_draft_expansion_reader", "")
		output, err := expand(ctx, reader, schema)
		denied(t, output, err, "SQLSTATE 42501")
		if got := state(t, path); got != "unprepared" {
			t.Fatalf("reader changed state: %s", got)
		}
	})

	type outcome struct {
		output []byte
		err    error
	}
	blockedExpansion := func(t *testing.T, path, schema, lock string, action func(*sql.Tx)) outcome {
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
		callCtx, stop := context.WithTimeout(ctx, 5*time.Second)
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
			if err := observer.QueryRowContext(barrierCtx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name='maa_draft_expand_fixture' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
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
		action(tx)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		result := <-done
		consumed = true
		return result
	}
	t.Run("concurrent commands share one migration lock", func(t *testing.T) {
		const schema = "scope_draft_expand_busy"
		path := fixture(t, schema, true)
		result := blockedExpansion(t, path, schema, `LOCK TABLE smart_drafts IN ACCESS SHARE MODE`, func(_ *sql.Tx) {
			output, err := expand(ctx, path, schema)
			if !errors.Is(err, ErrMigrationBusy) || len(output) != 0 {
				t.Fatalf("second migration bypassed lock: %q, %v", output, err)
			}
		})
		applied(t, result.output, result.err, schema, true)
	})
	for _, alreadyExpanded := range []bool{false, true} {
		t.Run(fmt.Sprintf("repeatable read session rechecks locked metadata with expanded=%t", alreadyExpanded), func(t *testing.T) {
			schema := fmt.Sprintf("scope_draft_expand_rr_%t", alreadyExpanded)
			path := fixture(t, schema, true)
			if alreadyExpanded {
				output, err := expand(ctx, path, schema)
				applied(t, output, err, schema, true)
			}
			path = config(t, schema, "maa_fixture", "default_transaction_isolation='repeatable read'")
			result := blockedExpansion(t, path, schema, `LOCK TABLE sys_users IN ACCESS EXCLUSIVE MODE`, func(tx *sql.Tx) {
				if _, err := tx.ExecContext(ctx, `ALTER TABLE smart_drafts ALTER COLUMN user_id DROP NOT NULL`); err != nil {
					t.Fatal(err)
				}
			})
			denied(t, result.output, result.err, "unsafe_smart_draft_legacy_keys_or_hooks")
			want := "unprepared"
			if alreadyExpanded {
				want = "partial"
			}
			if got := state(t, path); got != want {
				t.Fatalf("waiter used stale metadata: got %s, want %s", got, want)
			}
		})
	}
	t.Run("target is rechecked after waiting for dependency locks", func(t *testing.T) {
		const schema = "scope_draft_expand_recheck"
		path := fixture(t, schema, true)
		result := blockedExpansion(t, path, schema, `LOCK TABLE sys_users IN ACCESS EXCLUSIVE MODE`, func(tx *sql.Tx) {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE smart_drafts ALTER COLUMN user_id DROP NOT NULL`); err != nil {
				t.Fatal(err)
			}
		})
		denied(t, result.output, result.err, "unsafe_smart_draft_legacy_keys_or_hooks")
		if got := state(t, path); got != "unprepared" {
			t.Fatalf("waiter applied stale precheck: %s", got)
		}
	})
}
