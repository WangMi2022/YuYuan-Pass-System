package datascope

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestMigrationIsolationPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	var database, user string
	if err := pool.QueryRowContext(ctx, `SELECT current_database(), current_user`).Scan(&database, &user); err != nil || database != cfg.Database || user != cfg.User {
		t.Fatal("unexpected database or role for migration isolation fixture")
	}
	exec := func(t *testing.T, statement string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	configuration := func(t *testing.T, schema, isolation string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		content := "system:\n  db-type: pgsql\npgsql:\n  path: 127.0.0.1\n  port: '5432'\n  db-name: maa_datascope_test\n  username: maa_fixture\n  config: sslmode=disable application_name=maa_migration_isolation_fixture search_path=" + schema
		if isolation != "" {
			content += " default_transaction_isolation='" + isolation + "'"
		}
		if err := os.WriteFile(path, []byte(content+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fixture := func(t *testing.T, schema string) string {
		t.Helper()
		quoted := pgx.Identifier{schema}.Sanitize()
		exec(t, `CREATE SCHEMA `+quoted+`; SET search_path = `+quoted+`;
			CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
			CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
			INSERT INTO sys_users VALUES (1,NULL,1);
			INSERT INTO sys_authorities VALUES (888,NULL)`)
		return configuration(t, schema, "")
	}
	type outcome struct {
		output []byte
		err    error
	}
	invoke := func(callCtx context.Context, path, mode string, extra ...string) outcome {
		args := []string{mode, "--config", path}
		switch mode {
		case "bootstrap":
			args = append(args, "--expect-db", cfg.Database, "--confirm-bootstrap")
		case "expand-schedule":
			args = append(args, "--expect-db", cfg.Database, "--confirm-schedule-expand")
		}
		var output bytes.Buffer
		err := Run(callCtx, append(args, extra...), &output)
		return outcome{output.Bytes(), err}
	}
	plan := func(t *testing.T, path string, extra ...string) Report {
		t.Helper()
		result := invoke(ctx, path, "plan", extra...)
		var report Report
		if result.err != nil || json.Unmarshal(result.output, &report) != nil {
			t.Fatalf("fresh public plan: %q, %v", result.output, result.err)
		}
		return report
	}
	blocked := func(t *testing.T, path, mode, lock string, action func(*sql.Tx)) outcome {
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
		go func() { done <- invoke(callCtx, path, mode) }()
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
			if err := observer.QueryRowContext(barrierCtx, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity WHERE application_name='maa_migration_isolation_fixture'
				AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case result := <-done:
				consumed = true
				t.Fatalf("command ended before exact lock barrier: %q, %v", result.output, result.err)
			case <-barrierCtx.Done():
				t.Fatal("command did not reach exact lock barrier")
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

	bootstrap := func(t *testing.T, path string) BootstrapResult {
		t.Helper()
		result := invoke(ctx, path, "bootstrap")
		var applied BootstrapResult
		if result.err != nil || json.Unmarshal(result.output, &applied) != nil {
			t.Fatalf("public bootstrap: %q, %v", result.output, result.err)
		}
		return applied
	}
	for index, isolation := range []string{"read committed", "repeatable read", "serializable"} {
		t.Run("bootstrap rejects a second tenant committed during its organization lock wait/"+isolation, func(t *testing.T) {
			schema := fmt.Sprintf("scope_migration_organization_%d", index)
			path := fixture(t, schema)
			bootstrap(t, path)
			exec(t, `INSERT INTO sys_users (id,enable) VALUES (2,1)`)
			path = configuration(t, schema, isolation)
			result := blocked(t, path, "bootstrap", `LOCK TABLE sys_tenants IN ROW EXCLUSIVE MODE`, func(tx *sql.Tx) {
				if _, err := tx.ExecContext(ctx, `INSERT INTO sys_tenants (code,name) VALUES ('peer','fixture peer')`); err != nil {
					t.Fatal(err)
				}
			})
			if result.err == nil || !strings.Contains(result.err.Error(), "multiple_tenants") || len(result.output) != 0 {
				t.Fatalf("ambiguous bootstrap must fail without JSON after lock wait: %q, %v", result.output, result.err)
			}
			if fresh := plan(t, path); fresh.CanBootstrap || fresh.Users != (UserSummary{Total: 2, Assigned: 1, Unassigned: 1}) || fresh.Organization.Tenants != 2 || fresh.Organization.Memberships != 1 {
				t.Fatalf("blocked bootstrap changed assignments or omitted the new tenant: %+v", fresh)
			}
		})
		for _, alreadyReady := range []bool{false, true} {
			t.Run(fmt.Sprintf("bootstrap includes the user committed during its identity lock wait/%s/ready=%t", isolation, alreadyReady), func(t *testing.T) {
				schema := fmt.Sprintf("scope_migration_identity_%d_%t", index, alreadyReady)
				path := fixture(t, schema)
				if alreadyReady {
					bootstrap(t, path)
				}
				path = configuration(t, schema, isolation)
				result := blocked(t, path, "bootstrap", `LOCK TABLE sys_users IN ACCESS EXCLUSIVE MODE`, func(tx *sql.Tx) {
					if _, err := tx.ExecContext(ctx, `INSERT INTO sys_users (id,enable) VALUES (2,1)`); err != nil {
						t.Fatal(err)
					}
				})
				var applied BootstrapResult
				if result.err != nil || json.Unmarshal(result.output, &applied) != nil {
					t.Fatalf("bootstrap after lock wait: %q, %v", result.output, result.err)
				}
				wantChanges := int64(2)
				if alreadyReady {
					wantChanges = 1
				}
				wantUsers := UserSummary{Total: 2, Assigned: 2}
				if applied.UsersAssigned != wantChanges || applied.PrimaryMembershipsChanged != wantChanges || applied.Report.Users != wantUsers || applied.Report.Roles != (RoleSummary{Total: 1, Unconfigured: 1}) {
					t.Fatalf("bootstrap omitted the concurrently committed user or changed roles: %+v", applied)
				}
				if fresh := plan(t, path); fresh.Users != wantUsers || fresh.Organization.Memberships != 2 {
					t.Fatalf("successful bootstrap disagrees with a fresh public plan: %+v", fresh)
				}
				if repeated := bootstrap(t, path); repeated.UsersAssigned != 0 || repeated.PrimaryMembershipsChanged != 0 || repeated.Report.Users != wantUsers || repeated.Report.Organization.Memberships != 2 {
					t.Fatalf("repeated bootstrap changed existing assignments: %+v", repeated)
				}
			})
		}
		for _, alreadyExpanded := range []bool{false, true} {
			t.Run(fmt.Sprintf("schedule expansion rechecks keys changed during its dependency wait/%s/expanded=%t", isolation, alreadyExpanded), func(t *testing.T) {
				schema := fmt.Sprintf("scope_migration_schedule_%d_%t", index, alreadyExpanded)
				path := fixture(t, schema)
				bootstrap(t, path)
				exec(t, `CREATE TABLE work_schedules (id bigint PRIMARY KEY, user_id bigint NOT NULL, deleted_at timestamptz);
					CREATE TABLE work_schedule_notifications (id bigint PRIMARY KEY, schedule_id bigint NOT NULL, user_id bigint NOT NULL, deleted_at timestamptz);
					INSERT INTO work_schedules VALUES (10,1,NULL);
					INSERT INTO work_schedule_notifications VALUES (20,10,1,NULL)`)
				if alreadyExpanded {
					result := invoke(ctx, path, "expand-schedule")
					var applied ScheduleExpansionResult
					if result.err != nil || json.Unmarshal(result.output, &applied) != nil || !applied.Applied || applied.TenantSchema != "expanded" {
						t.Fatalf("fixture expansion: %q, %v", result.output, result.err)
					}
				}
				path = configuration(t, schema, isolation)
				result := blocked(t, path, "expand-schedule", `LOCK TABLE sys_users IN ACCESS EXCLUSIVE MODE`, func(tx *sql.Tx) {
					if _, err := tx.ExecContext(ctx, `ALTER TABLE work_schedules ALTER COLUMN user_id DROP NOT NULL`); err != nil {
						t.Fatal(err)
					}
				})
				if result.err == nil || !strings.Contains(result.err.Error(), "nullable_legacy_keys") || len(result.output) != 0 {
					t.Fatalf("unsafe expansion must fail without JSON after lock wait: %q, %v", result.output, result.err)
				}
				want := "unprepared"
				if alreadyExpanded {
					want = "partial"
				}
				if fresh := plan(t, path, "--module", "schedule"); fresh.Schedule == nil || fresh.Schedule.TenantSchema != want {
					t.Fatalf("expansion used stale structure: %+v", fresh.Schedule)
				}
			})
		}
	}
}
