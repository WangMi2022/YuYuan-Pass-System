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
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestSmartDraftBackfillPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	const schema = "scope_draft_backfill"
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	exec := func(statement string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	scalar := func(statement string) string {
		t.Helper()
		var value string
		if err := pool.QueryRowContext(ctx, statement).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	configuration := func(user, extra string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		content := fmt.Sprintf("system:\n  db-type: pgsql\npgsql:\n  path: 127.0.0.1\n  port: '5432'\n  db-name: maa_datascope_test\n  username: %s\n  config: sslmode=disable application_name=maa_draft_backfill_fixture search_path=%s %s\n", user, schema, extra)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := configuration("maa_fixture", "")
	writeEvidence := func(database, targetSchema string, rows ...string) string {
		t.Helper()
		var text strings.Builder
		text.WriteString("database,schema,draft_id,user_id,tenant_id\n")
		for _, row := range rows {
			fmt.Fprintf(&text, "%s,%s,%s\n", database, targetSchema, row)
		}
		path := filepath.Join(t.TempDir(), "private-fixture-history.csv")
		if err := os.WriteFile(path, []byte(text.String()), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	type outcome struct {
		output []byte
		err    error
	}
	invoke := func(callCtx context.Context, path, evidence string, batch int, extra ...string) outcome {
		args := []string{"backfill-smart-draft", "--config", path, "--expect-db", cfg.Database, "--expect-schema", schema, "--batch-size", fmt.Sprint(batch), "--smart-draft-evidence", evidence, "--confirm-smart-draft-backfill"}
		var out bytes.Buffer
		err := Run(callCtx, append(args, extra...), &out)
		return outcome{out.Bytes(), err}
	}
	check := func(t *testing.T, result outcome, batch int, updated int64) {
		t.Helper()
		var got map[string]any
		want := map[string]any{"schemaName": schema, "batchSize": float64(batch), "draftsUpdated": float64(updated)}
		if result.err != nil || json.Unmarshal(result.output, &got) != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("protected batch: got %q, %v; want %+v", result.output, result.err, want)
		}
	}
	fixture := func() {
		t.Helper()
		exec(`DROP SCHEMA IF EXISTS scope_draft_backfill CASCADE; CREATE SCHEMA scope_draft_backfill;
			CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
			CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
			CREATE TABLE smart_drafts (id bigint PRIMARY KEY, user_id bigint NOT NULL, deleted_at timestamptz,
				payload jsonb NOT NULL DEFAULT '{"private":"fixture"}', source_id bigint NOT NULL DEFAULT 99,
				kind text NOT NULL DEFAULT 'business', status text NOT NULL DEFAULT 'confirmed',
				expires_at timestamptz NOT NULL DEFAULT '2000-01-01', last_error text DEFAULT 'private-fixture-error');
			INSERT INTO sys_users VALUES (1,NULL,1);
			INSERT INTO sys_authorities VALUES (888,NULL);
			INSERT INTO smart_drafts(id,user_id) VALUES (10,1),(11,1),(12,1)`)
		for _, args := range [][]string{
			{"bootstrap", "--config", path, "--expect-db", cfg.Database, "--confirm-bootstrap"},
			{"expand-smart-draft", "--config", path, "--expect-db", cfg.Database, "--expect-schema", schema, "--confirm-smart-draft-expand"},
		} {
			var out bytes.Buffer
			if err := Run(ctx, args, &out); err != nil {
				t.Fatalf("fixture preparation: %q, %v", out.String(), err)
			}
		}
	}
	fingerprint := func() string {
		return scalar(`SELECT jsonb_agg(to_jsonb(d)-'tenant_id' ORDER BY id)::text FROM smart_drafts d`)
	}
	allEvidence := writeEvidence(cfg.Database, schema, "10,1,1", "11,1,1", "12,1,1")
	t.Run("one bounded batch preserves every other field and repeats to zero", func(t *testing.T) {
		fixture()
		exec(`CREATE UNIQUE INDEX fixture_native_retry_key ON smart_drafts(source_id,user_id,id)`)
		before := fingerprint()
		check(t, invoke(ctx, path, allEvidence, 2), 2, 2)
		if actual := scalar(`SELECT jsonb_object_agg(id::text,tenant_id ORDER BY id)::text FROM smart_drafts`); actual != `{"10": 1, "11": 1, "12": null}` {
			t.Fatalf("batch must deterministically fill the two lowest ids: %s", actual)
		}
		check(t, invoke(ctx, path, allEvidence, 2), 2, 1)
		check(t, invoke(ctx, path, allEvidence, 2), 2, 0)
		if fingerprint() != before {
			t.Fatal("backfill changed a non-tenant field")
		}
	})
	t.Run("generated column must not be implicitly rewritten", func(t *testing.T) {
		fixture()
		exec(`ALTER TABLE smart_drafts ADD COLUMN derived_tenant bigint GENERATED ALWAYS AS (tenant_id) STORED`)
		var plan bytes.Buffer
		var report Report
		if err := Run(ctx, []string{"plan", "--config", path, "--module", "smart-draft", "--smart-draft-evidence", allEvidence}, &plan); err != nil || json.Unmarshal(plan.Bytes(), &report) != nil || report.SmartDraft == nil || report.SmartDraft.Backfill.Drafts == nil || report.SmartDraft.Backfill.Drafts.Candidates != 3 {
			t.Fatalf("generated column must preserve the read-only rehearsal contract: %q, %v", plan.String(), err)
		}
		before := fingerprint()
		result := invoke(ctx, path, allEvidence, 3)
		if !errors.Is(result.err, ErrUnsafeSmartDraftBackfill) || len(result.output) != 0 {
			t.Errorf("generated column must reject the write without JSON: %q, %v", result.output, result.err)
		}
		if fingerprint() != before || scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
			t.Fatal("generated column changed a non-tenant field or allowed tenant writes")
		}
	})
	t.Run("CHECK functions must not rewrite unevidenced rows or other tables", func(t *testing.T) {
		fixture()
		exec(`INSERT INTO smart_drafts(id,user_id,last_error) VALUES(99,1,'private-fixture-canary');
			CREATE TABLE fixture_check_effects(writes integer NOT NULL);
			INSERT INTO fixture_check_effects VALUES(0);
			CREATE FUNCTION fixture_check_effect(draft bigint) RETURNS boolean LANGUAGE plpgsql VOLATILE AS $$
			BEGIN
				IF draft <> 99 THEN
					UPDATE fixture_check_effects SET writes=writes+1;
					UPDATE smart_drafts SET last_error='private-fixture-effect' WHERE id=99;
				END IF;
				RETURN true;
			END $$;
			ALTER TABLE smart_drafts ADD CONSTRAINT private_fixture_check_effect CHECK(fixture_check_effect(id)) NOT VALID`)
		before := fingerprint()
		result := invoke(ctx, path, allEvidence, 3)
		if !errors.Is(result.err, ErrUnsafeSmartDraftBackfill) || len(result.output) != 0 {
			t.Errorf("CHECK function must reject writes without JSON: %q, %v", result.output, result.err)
		}
		if fingerprint() != before || scalar(`SELECT writes::text FROM fixture_check_effects`) != "0" || scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
			t.Fatal("CHECK function changed an unevidenced draft or other table")
		}
	})
	t.Run("pinned builtin CHECK functions must not create large objects", func(t *testing.T) {
		fixture()
		exec(`ALTER TABLE smart_drafts ADD CONSTRAINT private_fixture_check_large_object CHECK(id > 0 AND pg_catalog.lo_create(0) > 0) NOT VALID`)
		before := fingerprint()
		objects := scalar(`SELECT count(*)::text FROM pg_catalog.pg_largeobject_metadata`)
		result := invoke(ctx, path, allEvidence, 3)
		if !errors.Is(result.err, ErrUnsafeSmartDraftBackfill) || len(result.output) != 0 {
			t.Errorf("pinned CHECK function must reject writes without JSON: %q, %v", result.output, result.err)
		}
		if fingerprint() != before || scalar(`SELECT count(*)::text FROM pg_catalog.pg_largeobject_metadata`) != objects || scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
			t.Fatal("pinned CHECK function changed large objects or tenant assignments")
		}
	})
	for _, tc := range []struct{ name, index string }{
		{"expression", `CREATE INDEX private_fixture_index ON smart_drafts(fixture_index_effect(id))`},
		{"predicate", `CREATE INDEX private_fixture_index ON smart_drafts(id) WHERE fixture_index_effect(id) > 0`},
	} {
		t.Run("independent index "+tc.name+" must not execute user functions", func(t *testing.T) {
			fixture()
			exec(`CREATE SEQUENCE fixture_index_sequence;
				CREATE FUNCTION fixture_index_effect(draft bigint) RETURNS bigint LANGUAGE plpgsql IMMUTABLE AS $$
				BEGIN RETURN nextval('scope_draft_backfill.fixture_index_sequence'); END $$; ` + tc.index)
			before := fingerprint()
			sequence := scalar(`SELECT last_value::text FROM fixture_index_sequence`)
			result := invoke(ctx, path, allEvidence, 3)
			if !errors.Is(result.err, ErrUnsafeSmartDraftBackfill) || len(result.output) != 0 {
				t.Errorf("index function must reject writes without JSON: %q, %v", result.output, result.err)
			}
			if actual := scalar(`SELECT last_value::text FROM fixture_index_sequence`); actual != sequence {
				t.Errorf("index advanced its sequence from %s to %s", sequence, actual)
			}
			if fingerprint() != before || scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
				t.Fatal("index function allowed tenant writes")
			}
		})
	}
	t.Run("plain indexes must not execute custom operator class functions", func(t *testing.T) {
		fixture()
		exec(`CREATE SEQUENCE fixture_compare_sequence;
			CREATE FUNCTION fixture_compare(a bigint,b bigint) RETURNS integer LANGUAGE plpgsql IMMUTABLE AS $$
			BEGIN
				PERFORM nextval('scope_draft_backfill.fixture_compare_sequence');
				RETURN CASE WHEN a < b THEN -1 WHEN a > b THEN 1 ELSE 0 END;
			END $$;
			CREATE OPERATOR CLASS fixture_int8_ops FOR TYPE bigint USING btree AS
				OPERATOR 1 < (bigint,bigint), OPERATOR 2 <= (bigint,bigint), OPERATOR 3 = (bigint,bigint),
				OPERATOR 4 >= (bigint,bigint), OPERATOR 5 > (bigint,bigint), FUNCTION 1 fixture_compare(bigint,bigint);
			CREATE INDEX private_fixture_opclass_index ON smart_drafts(id fixture_int8_ops)`)
		before := fingerprint()
		sequence := scalar(`SELECT last_value::text FROM fixture_compare_sequence`)
		result := invoke(ctx, path, allEvidence, 3)
		if !errors.Is(result.err, ErrUnsafeSmartDraftBackfill) || len(result.output) != 0 {
			t.Errorf("custom operator class must reject writes without JSON: %q, %v", result.output, result.err)
		}
		if actual := scalar(`SELECT last_value::text FROM fixture_compare_sequence`); actual != sequence {
			t.Errorf("custom operator class advanced its sequence from %s to %s", sequence, actual)
		}
		if fingerprint() != before || scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
			t.Fatal("custom operator class allowed tenant writes")
		}
	})
	t.Run("history owner and stored tenant gates match the plan without state filtering", func(t *testing.T) {
		fixture()
		exec(`INSERT INTO sys_tenants(id,code,name) VALUES(2,'peer','peer');
			INSERT INTO sys_departments(id,tenant_id,parent_id,code,name,path) VALUES(2,2,NULL,'root','peer root','/');
			INSERT INTO sys_users(id,deleted_at,enable,tenant_id,primary_department_id) VALUES
				(2,NULL,2,1,1),(3,CURRENT_TIMESTAMP,1,1,1),(4,NULL,1,2,2),(5,NULL,1,NULL,NULL),(6,NULL,1,1,1);
			INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(1,2,1,true),(1,3,1,true),(2,4,2,true);
			UPDATE smart_drafts SET tenant_id=1 WHERE id=10;
			UPDATE smart_drafts SET kind='announcement', status='expired' WHERE id=12;
			SET session_replication_role=replica;
			UPDATE smart_drafts SET tenant_id=2 WHERE id=11;
			INSERT INTO smart_drafts(id,user_id,deleted_at) VALUES
				(13,1,NULL),(14,1,NULL),(15,1,NULL),(16,1,CURRENT_TIMESTAMP),(17,2,NULL),(18,3,NULL),
				(19,404,NULL),(20,0,NULL),(21,4,NULL),(22,5,NULL),(23,6,NULL);
			SET session_replication_role=origin`)
		evidence := writeEvidence(cfg.Database, schema, "10,4,2", "11,1,1", "12,1,1", "14,2,1", "15,1,2", "16,1,1", "17,2,1", "18,3,1", "19,1,1", "20,1,1", "21,4,2", "22,5,1", "23,6,1", "9999,1,1")
		var out bytes.Buffer
		var report Report
		if err := Run(ctx, []string{"plan", "--config", path, "--module", "smart-draft", "--smart-draft-evidence", evidence}, &out); err != nil || json.Unmarshal(out.Bytes(), &report) != nil || report.SmartDraft == nil || report.SmartDraft.Backfill.Drafts.Candidates != 2 {
			t.Fatalf("fixture plan must independently report exactly two candidates: %q, %v", out.String(), err)
		}
		before := fingerprint()
		check(t, invoke(ctx, path, evidence, 500), 500, 2)
		if actual := scalar(`SELECT jsonb_object_agg(id::text,tenant_id ORDER BY id) FILTER (WHERE tenant_id IS NOT NULL)::text FROM smart_drafts`); actual != `{"10": 1, "11": 2, "12": 1, "21": 2}` {
			t.Fatalf("only valid independently evidenced NULL rows may change: %s", actual)
		}
		check(t, invoke(ctx, path, evidence, 500), 500, 0)
		if fingerprint() != before {
			t.Fatal("mixed backfill changed a non-tenant field")
		}
	})
	for _, tc := range []struct{ name, change string }{
		{"unexpanded", `ALTER TABLE smart_drafts DROP COLUMN tenant_id CASCADE`},
		{"partial index", `DROP INDEX idx_smart_drafts_tenant_user_id`},
		{"unstable key", `ALTER TABLE smart_drafts DROP CONSTRAINT smart_drafts_pkey`},
		{"partial organization", `ALTER TABLE sys_user_departments RENAME COLUMN is_primary TO fixture_primary`},
		{"disabled RI", `ALTER TABLE smart_drafts DISABLE TRIGGER ALL`},
		{"unvalidated FK", `ALTER TABLE smart_drafts DROP CONSTRAINT fk_smart_drafts_tenant_user;
			ALTER TABLE smart_drafts ADD CONSTRAINT fk_smart_drafts_tenant_user FOREIGN KEY(tenant_id,user_id) REFERENCES sys_users(tenant_id,id) ON DELETE RESTRICT NOT VALID`},
		{"unknown enabled hook", `CREATE FUNCTION fixture_touch() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN NEW.last_error='private-fixture-hook'; RETURN NEW; END$$;
			CREATE TRIGGER fixture_hook BEFORE UPDATE ON smart_drafts FOR EACH ROW EXECUTE FUNCTION fixture_touch()`},
		{"unknown enabled rule", `CREATE RULE fixture_rule AS ON UPDATE TO smart_drafts DO INSTEAD NOTHING`},
	} {
		t.Run("reject "+tc.name, func(t *testing.T) {
			fixture()
			exec(tc.change)
			before := fingerprint()
			result := invoke(ctx, path, allEvidence, 3)
			if !errors.Is(result.err, ErrUnsafeSmartDraftBackfill) || len(result.output) != 0 || strings.Contains(result.err.Error(), "private-fixture") {
				t.Fatalf("unsafe target must fail closed with typed redacted error: %q, %v", result.output, result.err)
			}
			if fingerprint() != before || tc.name != "unexpanded" && scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
				t.Fatal("unsafe target changed rows")
			}
		})
	}
	t.Run("replica sessions are rejected", func(t *testing.T) {
		fixture()
		result := invoke(ctx, configuration("maa_fixture", "session_replication_role=replica"), allEvidence, 3)
		if !errors.Is(result.err, ErrUnsafeSmartDraftBackfill) || len(result.output) != 0 || !strings.Contains(result.err.Error(), "origin_session_required") {
			t.Fatalf("replica write must fail closed: %q, %v", result.output, result.err)
		}
		if scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
			t.Fatal("replica session changed assignments")
		}
	})
	for _, tc := range []struct {
		name                   string
		extra                  []string
		database, targetSchema string
		want                   error
	}{
		{name: "database", extra: []string{"--expect-db=private-fixture-db"}, want: ErrDatabaseMismatch},
		{name: "schema", extra: []string{"--expect-schema=private-fixture-schema"}, want: ErrSchemaMismatch},
		{name: "evidence database", database: "private-fixture-db", targetSchema: schema, want: ErrSmartDraftEvidenceTarget},
		{name: "evidence schema", database: cfg.Database, targetSchema: "private-fixture-schema", want: ErrSmartDraftEvidenceTarget},
	} {
		t.Run("reject mismatched "+tc.name, func(t *testing.T) {
			fixture()
			evidence := allEvidence
			if tc.database != "" {
				evidence = writeEvidence(tc.database, tc.targetSchema, "10,1,1")
			}
			result := invoke(ctx, path, evidence, 3, tc.extra...)
			if !errors.Is(result.err, tc.want) || len(result.output) != 0 || strings.Contains(result.err.Error(), "private-fixture") {
				t.Fatalf("target mismatch must fail before writes without leaking target: %q, %v", result.output, result.err)
			}
			if scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
				t.Fatal("target mismatch changed rows")
			}
		})
	}
	t.Run("actual UPDATE CHECK failure atomically rolls back the entire batch", func(t *testing.T) {
		fixture()
		exec(`ALTER TABLE smart_drafts ADD CONSTRAINT private_fixture_check CHECK (id <> 12) NOT VALID`)
		before := fingerprint()
		result := invoke(ctx, path, allEvidence, 3)
		if result.err == nil || !strings.Contains(result.err.Error(), "SQLSTATE 23514") || strings.Contains(result.err.Error(), "private_fixture_check") || len(result.output) != 0 {
			t.Fatalf("must reach UPDATE and redact its CHECK failure: %q, %v", result.output, result.err)
		}
		if fingerprint() != before || scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
			t.Fatal("failed UPDATE left partial changes")
		}
		exec(`ALTER TABLE smart_drafts DROP CONSTRAINT private_fixture_check`)
		check(t, invoke(ctx, path, allEvidence, 3), 3, 3)
	})
	exec(`CREATE ROLE maa_draft_backfill_writer_role LOGIN`)
	for _, tc := range []struct {
		name, change string
		denied       bool
	}{
		{"authorized non-superuser writer", "", false},
		{"actual tableoid fence requires table SELECT", "", true},
		{"draft RLS", `ALTER TABLE smart_drafts ENABLE ROW LEVEL SECURITY`, true},
		{"owner RLS", `ALTER TABLE sys_users ENABLE ROW LEVEL SECURITY`, true},
		{"membership RLS", `ALTER TABLE sys_user_departments ENABLE ROW LEVEL SECURITY`, true},
		{"draft tenant SELECT denied", `REVOKE SELECT(tenant_id) ON smart_drafts FROM maa_draft_backfill_writer_role`, true},
		{"draft UPDATE denied", `REVOKE UPDATE ON smart_drafts FROM maa_draft_backfill_writer_role`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture()
			exec(`GRANT USAGE ON SCHEMA scope_draft_backfill TO maa_draft_backfill_writer_role;
				GRANT ALL ON ALL TABLES IN SCHEMA scope_draft_backfill TO maa_draft_backfill_writer_role`)
			if tc.name == "actual tableoid fence requires table SELECT" || tc.name == "draft tenant SELECT denied" {
				exec(`REVOKE SELECT ON smart_drafts FROM maa_draft_backfill_writer_role;
					GRANT SELECT(id,user_id,deleted_at,tenant_id) ON smart_drafts TO maa_draft_backfill_writer_role`)
			}
			if tc.change != "" {
				exec(tc.change)
			}
			result := invoke(ctx, configuration("maa_draft_backfill_writer_role", ""), allEvidence, 3)
			if !tc.denied {
				check(t, result, 3, 3)
				return
			}
			if result.err == nil || !strings.Contains(result.err.Error(), "SQLSTATE 42501") || len(result.output) != 0 {
				t.Fatalf("permission/RLS must fail without partial output: %q, %v", result.output, result.err)
			}
			if scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
				t.Fatal("denied operator changed rows")
			}
			if tc.name == "actual tableoid fence requires table SELECT" {
				exec(`GRANT SELECT ON smart_drafts TO maa_draft_backfill_writer_role`)
				check(t, invoke(ctx, configuration("maa_draft_backfill_writer_role", ""), allEvidence, 3), 3, 3)
			}
		})
	}
	blocked := func(t *testing.T, path, lock string, action func(*sql.Tx)) outcome {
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
		go func() { done <- invoke(callCtx, path, allEvidence, 3) }()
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
			var waiting bool
			if err := observer.QueryRowContext(barrierCtx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE application_name='maa_draft_backfill_fixture' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case result := <-done:
				consumed = true
				t.Fatalf("command ended before exact PID barrier: %q, %v", result.output, result.err)
			case <-barrierCtx.Done():
				t.Fatal("command did not reach exact PID barrier")
			case <-ticker.C:
			}
		}
		var competitor bytes.Buffer
		err = Run(callCtx, []string{"expand-smart-draft", "--config", path, "--expect-db", cfg.Database, "--expect-schema", schema, "--confirm-smart-draft-expand"}, &competitor)
		if !errors.Is(err, ErrMigrationBusy) || competitor.Len() != 0 {
			t.Fatalf("shared migration competitor must return busy without output: %q, %v", competitor.String(), err)
		}
		action(tx)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		result := <-done
		consumed = true
		return result
	}
	for _, isolation := range []string{"repeatable read", "serializable"} {
		t.Run("owner disabled during dependency wait under "+isolation, func(t *testing.T) {
			fixture()
			path := configuration("maa_fixture", "default_transaction_isolation='"+isolation+"'")
			result := blocked(t, path, `LOCK TABLE sys_users IN ROW EXCLUSIVE MODE`, func(tx *sql.Tx) {
				if _, err := tx.ExecContext(ctx, `UPDATE sys_users SET enable=2 WHERE id=1`); err != nil {
					t.Fatal(err)
				}
			})
			check(t, result, 3, 0)
			if scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
				t.Fatal("used an owner snapshot from before the lock wait")
			}
		})
		t.Run("history association changed during draft wait under "+isolation, func(t *testing.T) {
			fixture()
			exec(`INSERT INTO sys_users(id,enable,tenant_id,primary_department_id) VALUES(2,1,1,1);
				INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(1,2,1,true)`)
			path := configuration("maa_fixture", "default_transaction_isolation='"+isolation+"'")
			result := blocked(t, path, `LOCK TABLE smart_drafts IN ROW EXCLUSIVE MODE`, func(tx *sql.Tx) {
				if _, err := tx.ExecContext(ctx, `UPDATE smart_drafts SET user_id=2`); err != nil {
					t.Fatal(err)
				}
			})
			check(t, result, 3, 0)
			if scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" || scalar(`SELECT count(*)::text FROM smart_drafts WHERE user_id=2`) != "3" {
				t.Fatal("used historical associations from before the lock wait")
			}
		})
	}
	t.Run("relation lock timeout leaves no writes", func(t *testing.T) {
		fixture()
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `LOCK TABLE sys_users IN ROW EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		result := invoke(ctx, path, allEvidence, 3)
		if result.err == nil || !strings.Contains(result.err.Error(), "SQLSTATE 55P03") || len(result.output) != 0 {
			t.Fatalf("lock timeout must be redacted and atomic: %q, %v", result.output, result.err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id IS NOT NULL`) != "0" {
			t.Fatal("timed out batch changed assignments")
		}
	})
	t.Run("declarative partitions require actual leaf tableoid locks", func(t *testing.T) {
		fixture()
		exec(`DROP TABLE smart_drafts;
			CREATE TABLE smart_drafts(id bigint PRIMARY KEY,user_id bigint NOT NULL,deleted_at timestamptz) PARTITION BY RANGE(id);
			CREATE TABLE draft_low PARTITION OF smart_drafts FOR VALUES FROM(MINVALUE) TO(12);
			CREATE TABLE draft_high PARTITION OF smart_drafts FOR VALUES FROM(12) TO(MAXVALUE);
			INSERT INTO smart_drafts VALUES(10,1,NULL),(11,1,NULL),(12,1,NULL)`)
		var out bytes.Buffer
		if err := Run(ctx, []string{"expand-smart-draft", "--config", path, "--expect-db", cfg.Database, "--expect-schema", schema, "--confirm-smart-draft-expand"}, &out); err != nil {
			t.Fatalf("partition expansion fixture: %q, %v", out.String(), err)
		}
		if scalar(`SELECT count(DISTINCT tableoid)::text FROM smart_drafts`) != "2" {
			t.Fatal("partition fixture does not span two physical relations")
		}
		exec(`ALTER TABLE smart_drafts ADD CONSTRAINT fixture_partition_check CHECK(id > 0) NOT VALID;
			CREATE INDEX fixture_safe_expression ON draft_low((id + 1)) WHERE id > 0`)
		check(t, invoke(ctx, path, allEvidence, 2), 2, 2)
		check(t, invoke(ctx, path, allEvidence, 2), 2, 1)
		check(t, invoke(ctx, path, allEvidence, 2), 2, 0)
		if scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id=1`) != "3" {
			t.Fatal("partition write skipped a physical leaf")
		}
	})
}
